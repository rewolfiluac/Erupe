package channelserver

import (
	"sync"
	"testing"
	"time"

	"erupe-ce/common/byteframe"
	"erupe-ce/network/mhfpacket"
)

func TestGuildRewardEligibility(t *testing.T) {
	db := SetupTestDB(t)
	player := func(name string) *Session {
		user := CreateTestUser(t, db, name)
		s := progressionSession(db, user, CreateTestCharacter(t, db, user, name))
		s.server.erupeConfig.GameplayOptions.TreasureHuntExpiry = 3600
		return s
	}
	host, member, other := player("host"), player("member"), player("other")
	guild := CreateTestGuild(t, db, host.charID, "guild")
	CreateTestGuild(t, db, other.charID, "other guild")
	db.MustExec("INSERT INTO guild_characters(guild_id, character_id) VALUES ($1,$2)", guild, member.charID)

	t.Run("adventure", func(t *testing.T) {
		var id uint32
		if err := db.Get(&id, `INSERT INTO guild_adventures(guild_id,destination,depart,return)
			VALUES ($1,1,$2,$3) RETURNING id`, guild, TimeAdjusted().Unix(), TimeAdjusted().Unix()+600); err != nil {
			t.Fatal(err)
		}
		claim := func(s *Session) bool {
			handleMsgMhfAcquireGuildAdventure(s, &mhfpacket.MsgMhfAcquireGuildAdventure{ID: id})
			return rewardAck(t, s)
		}
		if claim(member) {
			t.Error("accepted before return")
		}
		db.MustExec("UPDATE guild_adventures SET return=$1 WHERE id=$2", TimeAdjusted().Unix(), id)
		if claim(other) {
			t.Error("accepted by member of another guild")
		}
		if !claim(member) || claim(member) || !claim(host) {
			t.Error("expected one reward per guild member")
		}
	})
	t.Run("treasure", func(t *testing.T) {
		var id uint32
		if err := db.Get(&id, `INSERT INTO guild_hunts(guild_id,host_id,destination,level,hunt_data,cats_used)
			VALUES($1,$2,1,2,'','') RETURNING id`, guild, host.charID); err != nil {
			t.Fatal(err)
		}
		acquire := func(s *Session) bool {
			handleMsgMhfAcquireGuildTresure(s, &mhfpacket.MsgMhfAcquireGuildTresure{HuntID: id})
			return rewardAck(t, s)
		}
		report := func(s *Session, state uint16) bool {
			handleMsgMhfOperateGuildTresureReport(s, &mhfpacket.MsgMhfOperateGuildTresureReport{HuntID: id, State: state})
			return rewardAck(t, s)
		}
		if acquire(other) || acquire(member) || !acquire(host) || acquire(host) {
			t.Error("only the host may acquire the hunt once")
		}
		if report(other, 0) || report(member, 1) || report(member, 2) {
			t.Error("accepted outside guild or before the hunt was completed")
		}
		if !report(member, 0) || !report(member, 1) || report(other, 2) {
			t.Fatal("unexpected report or collection result")
		}
		alt := progressionSession(db, member.userID, member.charID)
		alt.server.erupeConfig.GameplayOptions.TreasureHuntExpiry = 3600
		var wg sync.WaitGroup
		for _, s := range []*Session{member, alt} {
			wg.Go(func() {
				handleMsgMhfOperateGuildTresureReport(s, &mhfpacket.MsgMhfOperateGuildTresureReport{HuntID: id, State: 2})
			})
		}
		wg.Wait()
		if rewardAck(t, member) == rewardAck(t, alt) {
			t.Fatal("expected one successful concurrent claim")
		}
		db.MustExec("UPDATE guild_hunts SET start=now()-interval '2 hours' WHERE id=$1", id)
		if report(host, 2) {
			t.Fatal("expired treasure was still available")
		}
		var claims int
		if err := db.Get(&claims, "SELECT count(*) FROM guild_hunts_claimed WHERE hunt_id=$1", id); err != nil || claims != 1 {
			t.Fatalf("claims=%d err=%v", claims, err)
		}
	})
	t.Run("hunt box", func(t *testing.T) {
		claim := func(s *Session) bool {
			handleMsgMhfGuildHuntdata(s, &mhfpacket.MsgMhfGuildHuntdata{Operation: 0})
			_, code, _ := parseAckBufData(t, (<-s.sendPackets).data)
			return code == 0
		}
		if err := host.server.guildRepo.InsertKillLog(host.charID, 42, 1, TimeAdjusted().Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
		if claim(member) {
			t.Error("accepted empty box")
		}
		if err := host.server.guildRepo.InsertKillLog(host.charID, 42, 1, TimeAdjusted()); err != nil {
			t.Fatal(err)
		}
		if claim(other) || !claim(member) || claim(member) {
			t.Error("expected one claim for new guild kills")
		}
	})
	t.Run("event points", func(t *testing.T) {
		db.MustExec("UPDATE guilds SET event_rp=10 WHERE id=$1", guild)
		if _, err := host.server.guildRepo.ExchangeEventRP(guild, other.charID, 1); err == nil {
			t.Error("spent another guild's event points")
		}
		if _, err := host.server.guildRepo.ExchangeEventRP(guild, host.charID, 11); err == nil {
			t.Error("spent more points than available")
		}
		var balance int
		if err := db.Get(&balance, "SELECT event_rp FROM guilds WHERE id=$1", guild); err != nil || balance != 10 {
			t.Errorf("balance after failed exchange = %d err %v", balance, err)
		}
	})
	t.Run("interception", func(t *testing.T) {
		for range 2 {
			handleMsgMhfAddUdTacticsPoint(member, &mhfpacket.MsgMhfAddUdTacticsPoint{QuestID: 58079, TacticsPoints: 10})
			if !rewardAck(t, member) {
				t.Fatal("interception failed")
			}
		}
		points, err := member.server.divaRepo.GetCharacterInterceptionPoints(member.charID)
		if err != nil || points["58079"] != 20 {
			t.Fatalf("expected 20 points, got %v, err %v", points, err)
		}
	})
}

func TestGuildDonationEligibility(t *testing.T) {
	db := SetupTestDB(t)
	uid := CreateTestUser(t, db, "donor")
	s := progressionSession(db, uid, CreateTestCharacter(t, db, uid, "TestPlayer"))
	guild := CreateTestGuild(t, db, s.charID, "guild")
	saveProgressionRank(t, s, 30, 0)
	data, err := GetCharacterSaveData(s, s.charID)
	if err != nil {
		t.Fatal(err)
	}
	data.RP = 10
	if err := data.Save(s); err != nil {
		t.Fatal(err)
	}
	donate := func(action mhfpacket.OperateGuildAction, amount uint32, want bool) {
		t.Helper()
		b := byteframe.NewByteFrame()
		b.WriteUint32(amount)
		handleMsgMhfOperateGuild(s, &mhfpacket.MsgMhfOperateGuild{GuildID: guild, Action: action, Data1: byteframe.NewByteFrameFromBytes(b.Data())})
		if got := rewardAck(t, s); got != want {
			t.Errorf("donate %d action %d success %v want %v", amount, action, got, want)
		}
	}
	check := func(rp uint16, event, rank, room int) {
		t.Helper()
		c, err := GetCharacterSaveData(s, s.charID)
		if err != nil {
			t.Fatal(err)
		}
		var credited, today, rnk, rm int
		if err := db.QueryRow("SELECT event_rp, rp_today,rank_rp,room_rp FROM guilds g JOIN guild_characters m ON g.id=m.guild_id WHERE g.id=$1", guild).Scan(&credited, &today, &rnk, &rm); err != nil {
			t.Fatal(err)
		}
		if c.RP != rp || credited != event || today != event || rnk != rank || rm != room {
			t.Errorf("personal RP=%d event=%d today=%d rank=%d room=%d", c.RP, credited, today, rnk, rm)
		}
	}
	donate(mhfpacket.OperateGuildDonateEvent, 11, false)
	donate(mhfpacket.OperateGuildDonateEvent, 65537, false)
	check(10, 0, 0, 0)
	db.MustExec("ALTER TABLE guild_characters ADD CONSTRAINT reject_donation CHECK (rp_today=0) NOT VALID")
	defer db.MustExec("ALTER TABLE guild_characters DROP CONSTRAINT IF EXISTS reject_donation")
	donate(mhfpacket.OperateGuildDonateEvent, 3, false)
	check(10, 0, 0, 0)
	db.MustExec("ALTER TABLE guild_characters DROP CONSTRAINT reject_donation")
	donate(mhfpacket.OperateGuildDonateEvent, 4, true)
	donate(mhfpacket.OperateGuildDonateRank, 2, true)
	donate(mhfpacket.OperateGuildDonateRoom, 3, true)
	check(1, 4, 2, 3)
}

func TestMailAttachmentEligibility(t *testing.T) {
	repo, db, sender, recipient := setupMailRepo(t)
	s := progressionSession(db, 0, recipient)
	send := func(to uint32, item uint16) int {
		t.Helper()
		if err := repo.SendMail(sender, to, "test", "test", item, 1, false, false); err != nil {
			t.Fatal(err)
		}
		var id int
		if err := db.Get(&id, "SELECT max(id) FROM mail WHERE recipient_id=$1", to); err != nil {
			t.Fatal(err)
		}
		return id
	}
	claim := func(id int) bool {
		s.mailList = []int{id}
		handleMsgMhfOprtMail(s, &mhfpacket.MsgMhfOprtMail{Operation: mhfpacket.OperateMailAcquireItem})
		return rewardAck(t, s)
	}
	deleted := send(recipient, 10)
	if err := repo.MarkDeleted(deleted); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int{0, deleted, send(sender, 10), send(recipient, 0)} {
		if claim(id) {
			t.Errorf("accepted missing, deleted, foreign or empty mail %d", id)
		}
	}
	valid := send(recipient, 10)
	if !claim(valid) || claim(valid) {
		t.Error("expected one successful attachment claim")
	}
	var n int
	if err := db.Get(&n, "SELECT count(*) FROM mail WHERE attached_item_received"); err != nil || n != 1 {
		t.Fatalf("received %d, err %v", n, err)
	}
}
