package channelserver

import (
	"bytes"
	"sync"
	"testing"

	"erupe-ce/common/byteframe"
	"erupe-ce/common/mhfitem"
	cfg "erupe-ce/config"
	"erupe-ce/network/mhfpacket"

	"github.com/jmoiron/sqlx"
)

func setupProgressionDB(t *testing.T) *sqlx.DB {
	t.Helper()
	db := SetupTestDB(t)
	ApplyTestSchema(t, db)
	return db
}

func progressionSession(db *sqlx.DB, userID, charID uint32) *Session {
	server := createMockServer()
	server.erupeConfig.RealClientMode = cfg.ZZ
	SetTestDB(server, db)
	s := createMockSession(charID, server)
	s.userID = userID
	return s
}

func claimReward(s *Session, id uint32) {
	handleMsgMhfAcquireDistItem(s, &mhfpacket.MsgMhfAcquireDistItem{
		AckHandle: 123, DistributionType: 1, DistributionID: id,
	})
}

func rewardAck(t *testing.T, s *Session) bool {
	t.Helper()
	if len(s.sendPackets) != 1 {
		t.Fatalf("got %d packets for reward, want one ACK", len(s.sendPackets))
	}
	return parseSimpleAckError(t, (<-s.sendPackets).data) == 0
}

func giftBoxPayload(t *testing.T, s *Session, kind uint8) []byte {
	t.Helper()
	handleMsgMhfEnumerateWarehouse(s, &mhfpacket.MsgMhfEnumerateWarehouse{
		AckHandle: 124, BoxType: kind, BoxIndex: 10,
	})
	if len(s.sendPackets) != 1 {
		t.Fatalf("expected one gift box ACK, got %d", len(s.sendPackets))
	}
	_, code, data := parseAckBufData(t, (<-s.sendPackets).data)
	if code != 0 {
		t.Fatalf("reading gift box %d failed with code %d", kind, code)
	}
	return data
}

func giftItems(t *testing.T, s *Session) []mhfitem.MHFItemStack {
	t.Helper()
	items, err := decodeWarehouse(giftBoxPayload(t, s, 0), mhfitem.ReadWarehouseItem)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func giftEquipment(t *testing.T, s *Session) []mhfitem.MHFEquipment {
	t.Helper()
	equipment, err := decodeEquipment(giftBoxPayload(t, s, 1), cfg.ZZ)
	if err != nil {
		t.Fatal(err)
	}
	return equipment
}

func TestProgressionClaimRanksAndScope(t *testing.T) {
	db := setupProgressionDB(t)
	user := CreateTestUser(t, db, "hunter")
	s := progressionSession(db, user, CreateTestCharacter(t, db, user, "First"))
	alt := progressionSession(db, user, CreateTestCharacter(t, db, user, "Second"))
	rewards, err := s.server.distRepo.List(s.charID, 1)
	if err != nil || len(rewards) != 6 {
		t.Fatalf("before ranking up, got %d rewards, err %v", len(rewards), err)
	}
	ids := make(map[string]uint32)
	for _, reward := range rewards {
		ids[reward.EventName] = reward.ID
	}
	const (
		hr5 = "HR5突破の褒賞品"
		hr6 = "ＨＣへの招待状"
		gr1 = "Ｇ級武器・防具を強化しよう！"
	)
	check := func(s *Session, name string, success bool) {
		t.Helper()
		claimReward(s, ids[name])
		if got := rewardAck(t, s); got != success {
			t.Fatalf("%s: char %d claim success = %t, want %t", name, s.charID, got, success)
		}
	}
	db.MustExec("UPDATE characters SET hr=4")
	check(s, hr5, false)
	db.MustExec("UPDATE characters SET hr=5")
	check(s, hr5, true)
	check(s, hr5, false)
	check(s, hr6, false)

	s = progressionSession(db, user, s.charID)
	equipment := giftEquipment(t, s)
	items := giftItems(t, s)
	if len(equipment) != 10 || len(items) != 17 {
		t.Fatalf("fresh HR5 gift box: equipment %d/10, item stacks %d/17", len(equipment), len(items))
	}
	for i, equip := range equipment {
		if equip.ItemType != uint8((i/2+1)%5) || equip.Level != 1 {
			t.Fatalf("HR5 equipment %d = %+v", i, equip)
		}
	}
	db.MustExec("UPDATE characters SET hr=6")
	handleMsgMhfApplyDistItem(s, &mhfpacket.MsgMhfApplyDistItem{
		AckHandle: 125, DistributionType: 1, DistributionID: ids[hr6],
	})
	if len(s.sendPackets) != 1 {
		t.Fatal("missing HR6 preview")
	}
	_, code, preview := parseAckBufData(t, (<-s.sendPackets).data)
	bf := byteframe.NewByteFrameFromBytes(preview)
	if code != 0 || bf.ReadUint32() != ids[hr6] || bf.ReadUint16() != 1 ||
		bf.ReadUint8() != 7 || bf.ReadUint32() != 1472 || bf.ReadUint32() != 300 ||
		bf.ReadUint32() == 0 || bf.Err() != nil {
		t.Fatalf("expected 300 ポルタチケット桜 in HR6 preview, got %x", preview)
	}
	check(s, hr6, true)
	for _, name := range []string{"【ＨＲ２用】特典武具強化素材", "【ＨＲ４用】特典武具強化素材", "【ＨＲ５用】特典武具強化素材"} {
		check(s, name, true)
		check(alt, name, false)
	}
	db.MustExec("UPDATE users SET rights=4")
	check(s, gr1, false)
	db.MustExec("UPDATE characters SET hr=999, gr=1")
	db.MustExec("UPDATE users SET rights=2")
	check(s, gr1, false)
	db.MustExec("UPDATE users SET rights=4")
	check(s, gr1, true)
	check(alt, gr1, false)

	list, err := alt.server.distRepo.List(alt.charID, 1)
	if err != nil || len(list) != len(rewards) {
		t.Fatalf("second character: %d rewards, err %v", len(list), err)
	}
	for _, reward := range list {
		want := uint16(1)
		if reward.EventName == hr5 || reward.EventName == hr6 {
			want = 0
		}
		if reward.TimesAccepted != want {
			t.Errorf("%s: sibling has %d claims, want %d", reward.EventName, reward.TimesAccepted, want)
		}
	}
	check(alt, hr5, true)
	check(alt, hr6, true)
	items = giftItems(t, s)
	totals := make(map[uint16]int)
	for _, item := range items {
		totals[item.Item.ItemID] += int(item.Quantity)
	}
	if len(items) != 106 || totals[1472] != 990 || totals[1269] != 200 || totals[7267] != 330 {
		t.Fatalf("unexpected combined gift box: %d stacks, totals %v", len(items), totals)
	}

	other := CreateTestUser(t, db, "other")
	free := progressionSession(db, other, CreateTestCharacter(t, db, other, "Free"))
	free.server.erupeConfig.DefaultCourses = []uint16{2}
	db.MustExec("UPDATE characters SET hr=999, gr=1 WHERE id=$1", free.charID)
	check(free, gr1, true)
}

func TestProgressionConcurrentClaim(t *testing.T) {
	db := setupProgressionDB(t)
	user := CreateTestUser(t, db, "siblings")
	first := CreateTestCharacter(t, db, user, "One")
	second := CreateTestCharacter(t, db, user, "Two")
	db.MustExec("UPDATE characters SET hr=2")
	var id uint32
	if err := db.Get(&id, "SELECT id FROM distribution WHERE min_hr=2"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	var sessions []*Session
	for _, char := range []uint32{first, second, first, second} {
		s := progressionSession(db, user, char)
		sessions = append(sessions, s)
		wg.Go(func() {
			<-start
			claimReward(s, id)
		})
	}
	close(start)
	wg.Wait()
	var successes int
	for _, s := range sessions {
		if rewardAck(t, s) {
			successes++
		}
	}
	stacks := len(giftItems(t, sessions[0])) + len(giftItems(t, sessions[1]))
	var claims int
	if err := db.Get(&claims, "SELECT count(*) FROM distributions_accepted"); err != nil {
		t.Fatal(err)
	}
	if successes != 1 || claims != 1 || stacks != 25 {
		t.Fatalf("successes %d/1, claims %d/1, stacks %d/25", successes, claims, stacks)
	}
}

func TestProgressionClaimRollbackAndRetry(t *testing.T) {
	db := setupProgressionDB(t)
	user := CreateTestUser(t, db, "retry")
	s := progressionSession(db, user, CreateTestCharacter(t, db, user, "Retry"))
	db.MustExec("UPDATE characters SET hr=5")
	var id uint32
	if err := db.Get(&id, "SELECT id FROM distribution WHERE event_name='HR5突破の褒賞品'"); err != nil {
		t.Fatal(err)
	}
	db.MustExec("ALTER TABLE distributions_accepted ADD CONSTRAINT reject_claim CHECK (false)")
	claimReward(s, id)
	db.MustExec("ALTER TABLE distributions_accepted DROP CONSTRAINT reject_claim")
	if rewardAck(t, s) || len(giftItems(t, s)) != 0 || len(giftEquipment(t, s)) != 0 {
		t.Fatal("history failure left a partial reward")
	}

	broken := []byte{0, 1, 0, 0}
	db.MustExec("UPDATE warehouse SET item10=$1 WHERE character_id=$2", broken, s.charID)
	claimReward(s, id)
	data, err := s.server.houseRepo.GetWarehouseItemData(s.charID, 10)
	if rewardAck(t, s) || err != nil || !bytes.Equal(data, broken) || len(giftEquipment(t, s)) != 0 {
		t.Fatalf("malformed gift box was not preserved, err %v", err)
	}
	db.MustExec("UPDATE warehouse SET item10=NULL WHERE character_id=$1", s.charID)
	claimReward(s, id)
	if !rewardAck(t, s) || len(giftItems(t, s)) != 17 || len(giftEquipment(t, s)) != 10 {
		t.Fatal("retry after repair did not deliver the complete HR5 reward")
	}
}

func TestDistributionMixedRewardsCommitTogether(t *testing.T) {
	db := SetupTestDB(t)
	user := CreateTestUser(t, db, "custom")
	s := progressionSession(db, user, CreateTestCharacter(t, db, user, "Mixed"))
	s.server.erupeConfig.GameplayOptions.MaximumNP = 100
	id := createDistribution(t, db, nil, 1, "Mixed", "Two claims")
	db.MustExec("UPDATE distribution SET times_acceptable=2 WHERE id=$1", id)
	db.MustExec(`INSERT INTO distribution_items (distribution_id, item_type, item_id, quantity)
		VALUES ($1,7,910,3), ($1,17,NULL,75), ($1,19,NULL,1), ($1,20,NULL,2),
		       ($1,21,NULL,3), ($1,23,NULL,4), ($1,30,NULL,1), ($1,31,NULL,1)`, id)
	db.MustExec("UPDATE characters SET savedata_hash='invalid' WHERE id=$1", s.charID)
	claimReward(s, id)
	if rewardAck(t, s) {
		t.Fatal("claim succeeded with a bad save checksum")
	}
	db.MustExec("UPDATE characters SET savedata_hash=NULL WHERE id=$1", s.charID)
	for i, success := range []bool{true, true, false} {
		claimReward(s, id)
		if rewardAck(t, s) != success {
			t.Fatalf("attempt %d: want claim success %v", i+1, success)
		}
	}
	fp, premium, trial, err := s.server.userRepo.GetGachaPoints(user)
	if err != nil || fp != 6 || premium != 2 || trial != 4 {
		t.Fatalf("FP %d, premium %d, trial %d, err %v", fp, premium, trial, err)
	}
	np, err := s.server.charRepo.ReadInt(s.charID, "netcafe_points")
	if err != nil || np != 100 {
		t.Fatalf("netcafe points = %d, want cap of 100, err %v", np, err)
	}
	save, err := GetCharacterSaveData(s, s.charID)
	if err != nil {
		t.Fatal(err)
	}
	if gifts := len(giftItems(t, s)); save.RP != 8 || gifts != 2 {
		t.Fatalf("expected 8 RP and two gifts, got %d RP and %d gifts", save.RP, gifts)
	}
}
