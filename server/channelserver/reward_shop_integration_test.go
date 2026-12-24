package channelserver

import (
	"sync"
	"testing"

	"erupe-ce/common/byteframe"
	"erupe-ce/network/mhfpacket"
)

func TestRewardShopEligibility(t *testing.T) {
	_, db, cid := setupShopRepo(t)
	var uid uint32
	if err := db.Get(&uid, "SELECT user_id FROM characters WHERE id=$1", cid); err != nil {
		t.Fatal(err)
	}
	s := progressionSession(db, uid, cid)
	db.MustExec("UPDATE characters SET hr=30, netcafe_points=2,kouryou_point=1 WHERE id=$1", cid)
	db.MustExec("INSERT INTO shop_items (id,min_hr,min_gr,max_quantity,road_floors) VALUES(1,30,0,3,0),(2,99,0,0,0),(3,0,1,0,0),(4,0,0,0,5)")
	buy := func(pairs ...uint32) bool {
		b := byteframe.NewByteFrame()
		b.WriteUint16(uint16(len(pairs) / 2))
		for _, v := range pairs {
			b.WriteUint32(v)
		}
		handleMsgMhfAcquireExchangeShop(s, &mhfpacket.MsgMhfAcquireExchangeShop{RawDataPayload: b.Data()})
		return rewardAck(t, s)
	}
	for _, id := range []uint32{2, 3, 4, 99} {
		if buy(1, 1, id, 1) {
			t.Errorf("invalid item %d accepted", id)
		}
	}
	if !buy(1, 2) || buy(1, 2) || !buy(1, 1) {
		t.Error("wrong behavior at quantity cap")
	}
	var n int
	if err := db.Get(&n, "SELECT sum(bought) FROM shop_items_bought WHERE character_id=$1", cid); err != nil || n != 3 {
		t.Errorf("recorded %d purchases, want 3, err %v", n, err)
	}
	db.MustExec("UPDATE characters SET hr=99,gr=1 WHERE id=$1", cid)
	if buy(3, 1) {
		t.Error("cached GR qualified a non-G rank character")
	}
	db.MustExec("UPDATE characters SET hr=999 WHERE id=$1", cid)
	db.MustExec("INSERT INTO rengoku_score(character_id,max_stages_sp) VALUES ($1,5)", cid)
	db.MustExec("INSERT INTO shop_items(id,road_fatalis) VALUES(5,999)")
	if buy(5, 1) {
		t.Error("accepted unverifiable Fatalis requirement")
	}
	if !buy(2, 1, 3, 1, 4, 1) {
		t.Error("qualified purchase rejected")
	}
	db.MustExec("INSERT INTO fpoint_items(id,item_type,item_id,quantity,fpoints,buyable) VALUES (1,7,123,1,3,true),(2,7,321,1,2,false)")
	db.MustExec("UPDATE users SET frontier_points=3 WHERE id=$1", uid)
	fp := func(id uint32, item uint16) bool {
		handleMsgMhfExchangeFpoint2Item(s, &mhfpacket.MsgMhfExchangeFpoint2Item{TradeID: id, ItemType: 7, ItemId: item, Quantity: 1})
		return rewardAck(t, s)
	}
	if fp(2, 321) || fp(1, 321) || !fp(1, 123) || fp(1, 123) {
		t.Error("wrong FP purchase eligibility")
	}
	if err := db.Get(&n, "SELECT frontier_points FROM users WHERE id=$1", uid); err != nil || n != 0 {
		t.Errorf("FP=%d err %v", n, err)
	}
	handleMsgMhfExchangeItem2Fpoint(s, &mhfpacket.MsgMhfExchangeItem2Fpoint{TradeID: 1, ItemType: 7, ItemId: 123, Quantity: 1})
	if rewardAck(t, s) {
		t.Error("accepted exchange in wrong direction")
	}
	handleMsgMhfExchangeItem2Fpoint(s, &mhfpacket.MsgMhfExchangeItem2Fpoint{TradeID: 2, ItemType: 7, ItemId: 123, Quantity: 1})
	if rewardAck(t, s) {
		t.Error("accepted wrong item")
	}
	handleMsgMhfExchangeItem2Fpoint(s, &mhfpacket.MsgMhfExchangeItem2Fpoint{TradeID: 2, ItemType: 7, ItemId: 321, Quantity: 1})
	if !rewardAck(t, s) {
		t.Error("rejected listed trade-in")
	}
	handleMsgMhfAddKouryouPoint(s, &mhfpacket.MsgMhfAddKouryouPoint{KouryouPoints: 10})
	if _, code, _ := parseAckBufData(t, (<-s.sendPackets).data); code == 0 {
		t.Error("accepted points below required GR")
	}
	handleMsgMhfAcquireCafeItem(s, &mhfpacket.MsgMhfAcquireCafeItem{PointCost: 3})
	if rewardAck(t, s) {
		t.Error("accepted excessive NP cost")
	}
	handleMsgMhfExchangeKouryouPoint(s, &mhfpacket.MsgMhfExchangeKouryouPoint{KouryouPoints: 2})
	if _, code, _ := parseAckBufData(t, (<-s.sendPackets).data); code == 0 {
		t.Error("accepted excessive kouryou cost")
	}
	if err := db.Get(&n, "SELECT netcafe_points+kouryou_point FROM characters WHERE id=$1", cid); err != nil || n != 3 {
		t.Errorf("wallet total=%d err %v", n, err)
	}
	db.MustExec("UPDATE characters SET gr=999 WHERE id=$1", cid)
	handleMsgMhfAddKouryouPoint(s, &mhfpacket.MsgMhfAddKouryouPoint{KouryouPoints: 10})
	if _, code, _ := parseAckBufData(t, (<-s.sendPackets).data); code != 0 {
		t.Error("rejected max GR")
	}
	if err := db.Get(&n, "SELECT kouryou_point FROM characters WHERE id=$1", cid); err != nil || n != 11 {
		t.Errorf("points %d err %v", n, err)
	}
}

func TestRewardGachaEligibility(t *testing.T) {
	db := SetupTestDB(t)
	uid := CreateTestUser(t, db, "shopper")
	cid := CreateTestCharacter(t, db, uid, "Shopper")
	s := progressionSession(db, uid, cid)
	ensureGachaService(s.server)
	svc := s.server.gachaService
	setup := func(kind int) (uint32, uint32) {
		id := CreateTestGachaShop(t, db, "draw", kind)
		cost := CreateTestGachaEntry(t, db, id, 0, 0)
		reward := CreateTestGachaEntry(t, db, id, 100, 100)
		CreateTestGachaItem(t, db, reward, 7, 123, 1)
		return id, cost
	}
	normal, cost := setup(0)
	db.MustExec("UPDATE gacha_shop SET min_hr=299,min_gr=1 WHERE id=$1", normal)
	db.MustExec("UPDATE gacha_entries SET daily_limit=1,item_type=17,item_number=10 WHERE id=$1", cost)
	play := func() bool {
		r, err := svc.PlayNormalGacha(uid, cid, normal, 0)
		return err == nil && len(r.Rewards) == 1
	}
	db.MustExec("UPDATE characters SET hr=99,gr=1,netcafe_points=100 WHERE id=$1", cid)
	if play() {
		t.Error("accepted below minimum HR")
	}
	db.MustExec("UPDATE characters SET hr=299,gr=0 WHERE id=$1", cid)
	if play() {
		t.Error("accepted below minimum GR")
	}
	db.MustExec("UPDATE characters SET gr=1 WHERE id=$1", cid)
	if play() {
		t.Error("cached GR qualified a non-G rank character")
	}
	db.MustExec("UPDATE characters SET hr=999,netcafe_points=9 WHERE id=$1", cid)
	if play() {
		t.Error("accepted insufficient NP")
	}
	db.MustExec("UPDATE characters SET netcafe_points=100 WHERE id=$1", cid)
	var wg sync.WaitGroup
	success := make(chan bool, 2)
	for range 2 {
		wg.Go(func() { success <- play() })
	}
	wg.Wait()
	firstOK, secondOK := <-success, <-success
	if firstOK == secondOK {
		t.Error("expected exactly one draw at daily limit")
	}
	var pending, np int
	err := db.QueryRow("SELECT get_byte(gacha_items,0),netcafe_points FROM characters WHERE id=$1", cid).Scan(&pending, &np)
	if err != nil || pending != 1 || np != 90 {
		t.Errorf("pending=%d NP=%d, want 1 and 90, err %v", pending, np, err)
	}
	db.MustExec("UPDATE gacha_daily_uses SET period_start=period_start-interval '1 day' WHERE character_id=$1", cid)
	if !play() || play() {
		t.Error("daily limit did not reset on next day")
	}

	box, boxPrice := setup(4)
	db.MustExec("UPDATE gacha_entries SET rolls=2,item_type=17,item_number=10,daily_limit=1 WHERE id=$1", boxPrice)
	if _, err := svc.PlayBoxGacha(uid, cid, box, 0); err == nil {
		t.Error("accepted more rolls than remaining prizes")
	}
	if err := db.Get(&np, "SELECT netcafe_points FROM characters WHERE id=$1", cid); err != nil || np != 80 {
		t.Errorf("failed transaction NP=%d err=%v", np, err)
	}
	db.MustExec("UPDATE gacha_entries SET rolls=1,daily_limit=0 WHERE id=$1", boxPrice)
	db.MustExec("UPDATE users SET gacha_trial=-1 WHERE id=$1", uid)
	if _, err := svc.PlayNormalGacha(uid, cid, box, 0); err == nil {
		t.Error("accepted box as normal draw")
	}
	if _, err := svc.PlayBoxGacha(uid, cid, box, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PlayBoxGacha(uid, cid, box, 0); err == nil {
		t.Error("awarded exhausted box")
	}
	if err := svc.ResetBox(box, cid); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PlayBoxGacha(uid, cid, box, 0); err != nil {
		t.Fatal(err)
	}
	step, first := setup(1)
	CreateTestGachaItem(t, db, first, 7, 124, 1)
	db.MustExec("UPDATE gacha_entries SET rolls=0,frontier_points=30 WHERE id=$1", first)
	CreateTestGachaEntry(t, db, step, 1, 0)
	if _, err := svc.PlayStepupGacha(uid, cid, step, 1); err == nil {
		t.Error("accepted step 1 before step 0")
	}
	if r, err := svc.PlayStepupGacha(uid, cid, step, 0); err != nil || len(r.GuaranteedRewards) != 1 {
		t.Fatalf("guaranteed-only step failed %v", err)
	}
	var fp int
	if err := db.Get(&fp, "SELECT COALESCE(frontier_points,0) FROM users WHERE id=$1", uid); err != nil || fp != 30 {
		t.Errorf("FP=%d, want 30, err %v", fp, err)
	}
	if _, err := svc.PlayStepupGacha(uid, cid, step, 0); err == nil {
		t.Error("repeated step 0")
	}
	if _, err := svc.PlayStepupGacha(uid, cid, step, 1); err != nil {
		t.Fatal(err)
	}
}

func TestRewardGachaCostRollback(t *testing.T) {
	db := SetupTestDB(t)
	uid := CreateTestUser(t, db, "rollback")
	cid := CreateTestCharacter(t, db, uid, "Rollback")
	s := progressionSession(db, uid, cid)
	ensureGachaService(s.server)
	id := CreateTestGachaShop(t, db, "paid", 0)
	cost := CreateTestGachaEntry(t, db, id, 0, 0)
	prize := CreateTestGachaEntry(t, db, id, 100, 100)
	CreateTestGachaItem(t, db, prize, 7, 123, 1)
	db.MustExec("UPDATE users SET gacha_trial=3,gacha_premium=3 WHERE id=$1", uid)
	db.MustExec("UPDATE gacha_entries SET item_type=19,item_number=3 WHERE id=$1", cost)
	play := func() error { _, err := s.server.gachaService.PlayNormalGacha(uid, cid, id, 0); return err }
	check := func(wantTrial, wantPremium int) {
		t.Helper()
		var trial, premium int
		if err := db.QueryRow("SELECT gacha_trial,gacha_premium FROM users WHERE id=$1", uid).Scan(&trial, &premium); err != nil || trial != wantTrial || premium != wantPremium {
			t.Errorf("trial=%d premium=%d want %d,%d err %v", trial, premium, wantTrial, wantPremium, err)
		}
	}
	db.MustExec("ALTER TABLE characters ADD CONSTRAINT fail_gacha_save CHECK(gacha_items IS NULL)")
	err := play()
	db.MustExec("ALTER TABLE characters DROP CONSTRAINT fail_gacha_save")
	if err == nil {
		t.Error("accepted failed save")
	}
	check(3, 3)
	if err := play(); err != nil {
		t.Fatal(err)
	}
	check(0, 3)
	if err := play(); err != nil {
		t.Fatal(err)
	}
	if err := play(); err == nil {
		t.Error("accepted insufficient coins")
	}
	check(0, 0)
}

func TestRewardGachaReceiveRetry(t *testing.T) {
	db := SetupTestDB(t)
	uid := CreateTestUser(t, db, "retry")
	cid := CreateTestCharacter(t, db, uid, "Retry")
	s := progressionSession(db, uid, cid)
	receive := func(session *Session, freeze bool) byte {
		t.Helper()
		handleMsgMhfReceiveGachaItem(session, &mhfpacket.MsgMhfReceiveGachaItem{Freeze: freeze})
		_, code, content := parseAckBufData(t, (<-session.sendPackets).data)
		if code != 0 || len(content) == 0 {
			t.Fatalf("received invalid gacha response %d %v", code, content)
		}
		return content[0]
	}
	queue := make([]byte, 1+37*5)
	queue[0] = 37
	db.MustExec("UPDATE characters SET gacha_items=$1 WHERE id=$2", queue, cid)
	db.MustExec("ALTER TABLE characters ADD CONSTRAINT audit_pending CHECK (octet_length(gacha_items)=186)")
	failed := receive(s, false)
	db.MustExec("ALTER TABLE characters DROP CONSTRAINT audit_pending")
	if failed != 0 {
		t.Errorf("returned %d prizes after failed queue update", failed)
	}
	if n := receive(s, true); n != 36 {
		t.Errorf("preview gave %d items", n)
	}
	if a, b, c := receive(s, false), receive(s, false), receive(s, false); a != 36 || b != 1 || c != 0 {
		t.Errorf("received %d/%d/%d items, want 36/1/0", a, b, c)
	}
}
