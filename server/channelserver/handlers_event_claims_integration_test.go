package channelserver

import (
	"encoding/binary"
	"sync"
	"testing"

	"erupe-ce/network/mhfpacket"

	"github.com/jmoiron/sqlx"
)

func eventSession(t *testing.T) (*sqlx.DB, *Session) {
	t.Helper()
	db := SetupTestDB(t)
	u := CreateTestUser(t, db, "claimant")
	s := progressionSession(db, u, CreateTestCharacter(t, db, u, "Claimant"))
	s.server.erupeConfig.DebugOptions.FestaOverride = -1
	db.MustExec("UPDATE users SET rights=4 WHERE id=$1", u)
	db.MustExec("UPDATE characters SET hr=30,gr=1 WHERE id=$1", s.charID)
	return db, s
}

func TestCampaignEligibility(t *testing.T) {
	db, s := eventSession(t)
	db.MustExec(`INSERT INTO campaigns(id,stamps,reward_type,start_time,end_time)
        VALUES(1,0,1,now()-interval '1 hour',now()+interval '1 hour'),
              (2,1,2,now()-interval '1 hour',now()+interval '1 hour')`)
	db.MustExec("INSERT INTO campaign_codes (campaign_id,code) VALUES (1,'first'), (2,'quest')")
	db.MustExec(`INSERT INTO campaign_rewards(id,campaign_id,item_type,item_id,quantity)
        VALUES(1,1,7,100,2),(2,1,7,101,3),(3,2,9,40079,0),(4,2,7,102,1)`)
	db.MustExec("INSERT INTO event_quests(id,quest_type,quest_id) VALUES (8,9,40079),(9,9,100)")
	claim := func(want bool, ids ...uint32) {
		t.Helper()
		handleMsgMhfAcquireItem(s, &mhfpacket.MsgMhfAcquireItem{RewardIDs: ids})
		if got := rewardAck(t, s); got != want {
			t.Errorf("claim %v got %v, want %v", ids, got, want)
		}
	}
	apply := func(id uint32, code string, want bool) {
		t.Helper()
		handleMsgMhfApplyCampaign(s, &mhfpacket.MsgMhfApplyCampaign{CampaignID: id, Code: code})
		if got := rewardAck(t, s); got != want {
			t.Errorf("apply campaign %d got %v, want %v", id, got, want)
		}
	}
	transfer := func(id uint32, want bool) {
		t.Helper()
		handleMsgMhfTransferItem(s, &mhfpacket.MsgMhfTransferItem{ItemType: 9, QuestID: id})
		if got := rewardAck(t, s); got != want {
			t.Errorf("transfer quest %d got %v, want %v", id, got, want)
		}
	}
	listed := func(id uint32, want ...uint32) {
		t.Helper()
		handleMsgMhfEnumerateItem(s, &mhfpacket.MsgMhfEnumerateItem{CampaignID: id})
		_, code, data := parseAckBufData(t, (<-s.sendPackets).data)
		if code != 0 || len(data) < 2 || int(binary.BigEndian.Uint16(data)) != len(want) {
			t.Fatalf("campaign %d list = %x code=%d want %v", id, data, code, want)
		}
		for i, exp := range want {
			if got := binary.BigEndian.Uint32(data[2+20*i:]); got != exp {
				t.Errorf("listed %d, want %d", got, exp)
			}
		}
	}
	claim(false, 1)
	claim(false)
	transfer(8, false)
	db.MustExec("UPDATE campaigns SET min_hr=31 WHERE id=1")
	apply(1, "first", false)
	db.MustExec("UPDATE campaigns SET min_hr=30 WHERE id=1")
	apply(1, "first", true)
	apply(1, "first", false)
	for _, condition := range []string{"min_hr=31", "max_hr=29", "min_gr=1", "min_sr=1", "start_time=now()+interval '30 minutes'", "end_time=now()", "stamps=2"} {
		db.MustExec("UPDATE campaigns SET " + condition + " WHERE id=1")
		handleMsgMhfStateCampaign(s, &mhfpacket.MsgMhfStateCampaign{CampaignID: 1})
		_, code, data := parseAckBufData(t, (<-s.sendPackets).data)
		if code != 0 || len(data) < 4 || binary.BigEndian.Uint16(data[2:]) != 0 {
			t.Errorf("state %s got %x code=%d", condition, data, code)
		}
		listed(1)
		claim(false, 1)
		db.MustExec(`UPDATE campaigns SET min_hr=30,max_hr=30,min_sr=-1,min_gr=-1,stamps=1,start_time=now()-interval '1 hour',end_time=now()+interval '1 hour' WHERE id=1`)
	}
	claim(false, 1, 1)
	claim(false, 1, 4)
	listed(1, 1, 2)
	claim(true, 2)
	claim(false, 1, 2)
	listed(1, 1)
	claim(true, 1)
	listed(1)
	if campaignQuestAvailable(db, s.charID, EventQuest{ID: 8}) {
		t.Fatal("quest listed before code")
	}
	apply(2, "quest", true)
	if !campaignQuestAvailable(db, s.charID, EventQuest{ID: 8}) {
		t.Fatal("eligible quest not listed")
	}
	transfer(9, false)
	db.MustExec("UPDATE event_quests SET start_time=now()-interval '2 days',active_days=1 WHERE id=8")
	transfer(8, false)
	db.MustExec("UPDATE event_quests SET start_time=now() WHERE id=8")
	listed(2, 3)
	claim(false, 4)
	transfer(8, false)
	claim(true, 3)
	transfer(8, true)
	if campaignQuestAvailable(db, s.charID, EventQuest{ID: 8}) {
		t.Fatal("completed quest still available")
	}
	transfer(8, false)
	listed(2, 4)
	claim(false, 3)
	claim(true, 4)
	listed(2)
}

func TestFestaEligibility(t *testing.T) {
	db, s := eventSession(t)
	var id uint32
	if err := db.Get(&id, "INSERT INTO events(event_type,start_time) VALUES ('festa',now()-interval '8 days') RETURNING id"); err != nil {
		t.Fatal(err)
	}
	db.MustExec(`INSERT INTO festa_prizes(id,type,tier,souls_req,item_id,num_item) VALUES
        (1,'personal',1,10,500,1),(2,'guild',1,20,501,1),(3,'personal',2,10,502,1),(4,'personal',1,11,503,1)`)
	main := func(guild uint32) bool {
		handleMsgMhfAcquireFesta(s, &mhfpacket.MsgMhfAcquireFesta{FestaID: id, GuildID: guild})
		return rewardAck(t, s)
	}
	personal := func(id uint32) bool {
		handleMsgMhfAcquireFestaPersonalPrize(s, &mhfpacket.MsgMhfAcquireFestaPersonalPrize{PrizeID: id})
		return rewardAck(t, s)
	}
	guild := func(id uint32) bool {
		handleMsgMhfAcquireFestaIntermediatePrize(s, &mhfpacket.MsgMhfAcquireFestaIntermediatePrize{PrizeID: id})
		return rewardAck(t, s)
	}
	if main(0) || personal(1) || guild(2) {
		t.Fatal("non-member received festa prize")
	}
	g := CreateTestGuild(t, db, s.charID, "Hunters")
	db.MustExec("INSERT INTO festa_registrations(guild_id,team) VALUES($1,'blue')", g)
	if main(g) || personal(1) || guild(2) {
		t.Fatal("prize without souls")
	}
	db.MustExec("INSERT INTO festa_submissions VALUES ($1,$2,1,10,now())", s.charID, g)
	if main(g) || personal(0) || personal(2) || personal(3) || personal(4) || guild(1) || guild(2) {
		t.Fatal("wrong phase, type, tier, or insufficient souls")
	}
	if !personal(1) || personal(1) {
		t.Fatal("personal claim must succeed exactly once")
	}
	other := CreateTestCharacter(t, db, s.userID, "Second")
	db.MustExec("INSERT INTO guild_characters(guild_id,character_id) VALUES ($1,$2)", g, other)
	db.MustExec("INSERT INTO festa_submissions VALUES ($1,$2,1,10,now())", other, g)
	if !guild(2) || guild(2) {
		t.Fatal("guild claim must count guild souls and succeed once")
	}
	db.MustExec(`INSERT INTO festa_prizes(id,type,tier,souls_req,item_id,num_item) VALUES
      (5,'guild',1,20,508,1),(6,'guild',2,20,509,1)`)
	db.MustExec("UPDATE characters SET hr=299 WHERE id=$1", s.charID)
	if guild(6) || !guild(5) || guild(5) {
		t.Fatal("rank change should preserve remaining items of already started tier")
	}
	prizes, err := s.server.festaRepo.ListPrizes(s.charID, "personal")
	if err != nil || len(prizes) != 3 || prizes[1].ID != 3 || prizes[1].Claimed == 0 {
		t.Fatalf("rank change lost previous milestone in list: %v, err %v", prizes, err)
	}
	if personal(3) {
		t.Fatal("rank change allowed duplicate milestone")
	}
	db.MustExec("UPDATE events SET start_time=now()-interval '15 days'")
	db.MustExec("UPDATE festa_submissions SET timestamp=now()-interval '2 days'")
	db.MustExec("UPDATE users SET rights=0")
	if main(g) {
		t.Fatal("reward without course")
	}
	db.MustExec("UPDATE users SET rights=4")
	if main(g + 1) {
		t.Fatal("reward for another guild")
	}
	id++
	if main(g) {
		t.Fatal("wrong event ID")
	}
	id--
	var wg sync.WaitGroup
	sessions := []*Session{s, progressionSession(db, s.userID, s.charID)}
	for _, session := range sessions {
		session.server.erupeConfig.DebugOptions.FestaOverride = -1
		wg.Go(func() { handleMsgMhfAcquireFesta(session, &mhfpacket.MsgMhfAcquireFesta{FestaID: id, GuildID: g}) })
	}
	wg.Wait()
	if rewardAck(t, s) == rewardAck(t, sessions[1]) {
		t.Fatal("expected exactly one main prize")
	}
	db.MustExec("UPDATE events SET start_time=now()-interval '35 days'")
	db.MustExec("UPDATE characters SET hr=30 WHERE id=$1", s.charID)
	db.MustExec("UPDATE festa_submissions SET souls=100,timestamp=now()-interval '25 days'")
	if personal(4) {
		t.Fatal("claim after festival ended")
	}
	var n int
	if err := db.Get(&n, "SELECT count(*) FROM festa_prizes_accepted"); err != nil || n != 4 {
		t.Fatalf("history %d, want 3, err %v", n, err)
	}
}

func TestCampaignConcurrentCodeAndBatch(t *testing.T) {
	db, first := eventSession(t)
	db.MustExec(`INSERT INTO campaigns(id,stamps,reward_type,start_time,end_time)
        VALUES(1,1,1,now()-interval '1 hour',now()+interval '1 hour')`)
	db.MustExec(`INSERT INTO campaign_codes(campaign_id,code,multi) VALUES (1,'single',false),(1,'multi',true)`)
	db.MustExec(`INSERT INTO campaign_rewards(id,campaign_id,item_type,item_id,quantity)
        VALUES(1,1,7,100,2),(2,1,7,101,3)`)
	second := progressionSession(db, first.userID, CreateTestCharacter(t, db, first.userID, "Sibling"))
	var wg sync.WaitGroup
	for _, s := range []*Session{first, second} {
		wg.Go(func() { handleMsgMhfApplyCampaign(s, &mhfpacket.MsgMhfApplyCampaign{CampaignID: 1, Code: "single"}) })
	}
	wg.Wait()
	if rewardAck(t, first) == rewardAck(t, second) {
		t.Fatal("single-use code must be accepted once")
	}
	for _, s := range []*Session{first, second} {
		handleMsgMhfApplyCampaign(s, &mhfpacket.MsgMhfApplyCampaign{CampaignID: 1, Code: "multi"})
		if !rewardAck(t, s) {
			t.Fatal("multi-use code refused for new character")
		}
		handleMsgMhfApplyCampaign(s, &mhfpacket.MsgMhfApplyCampaign{CampaignID: 1, Code: "multi"})
		if rewardAck(t, s) {
			t.Fatal("multi-use code accepted twice by same character")
		}
		handleMsgMhfAcquireItem(s, &mhfpacket.MsgMhfAcquireItem{RewardIDs: []uint32{2, 1}})
		if !rewardAck(t, s) {
			t.Fatal("valid batch rejected")
		}
	}
	var n int
	if err := db.Get(&n, "SELECT count(*) FROM campaign_rewards_claimed"); err != nil || n != 4 {
		t.Fatalf("claimed %d, want 4, err %v", n, err)
	}
}

func TestFestaRegistrationAndSouls(t *testing.T) {
	db, s := eventSession(t)
	ensureFestaService(s.server)
	guild := CreateTestGuild(t, db, s.charID, "Hunters")
	var id uint32
	if err := db.Get(&id, "INSERT INTO events(event_type,start_time) VALUES ('festa',now()-interval '1 day') RETURNING id"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	second := progressionSession(db, s.userID, s.charID)
	second.server.erupeConfig.DebugOptions.FestaOverride = -1
	for _, session := range []*Session{s, second} {
		wg.Go(func() { handleMsgMhfEntryFesta(session, &mhfpacket.MsgMhfEntryFesta{FestaID: id, GuildID: guild}) })
	}
	wg.Wait()
	charge := func(g uint32, n uint16) bool {
		handleMsgMhfChargeFesta(s, &mhfpacket.MsgMhfChargeFesta{FestaID: id, GuildID: g, Souls: []uint16{n}})
		return rewardAck(t, s)
	}
	if rewardAck(t, s) == rewardAck(t, second) {
		t.Fatal("expected exactly one registration")
	}
	if charge(guild, 20) {
		t.Fatal("accepted souls during registration")
	}
	db.MustExec("UPDATE events SET start_time=now()-interval '8 days'")
	if charge(guild+1, 20) || charge(guild, 501) || !charge(guild, 20) {
		t.Fatal("invalid soul submission check")
	}
	db.MustExec("UPDATE events SET start_time=now()-interval '15 days'")
	if charge(guild, 20) {
		t.Fatal("accepted souls after hunt")
	}
	var n int
	if err := db.Get(&n, "SELECT sum(souls) FROM festa_submissions"); err != nil || n != 20 {
		t.Fatalf("submitted %d, want 20, err %v", n, err)
	}
}
