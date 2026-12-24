package channelserver

import (
	"encoding/binary"
	"fmt"
	"sync"
	"testing"
	"time"

	"erupe-ce/common/mhfcourse"
	"erupe-ce/network/mhfpacket"

	"github.com/jmoiron/sqlx"
)

func perkSession(t *testing.T, db *sqlx.DB, rights uint32) *Session {
	t.Helper()
	uid := CreateTestUser(t, db, fmt.Sprintf("perk%d", rights))
	db.MustExec("UPDATE users SET rights=$1 WHERE id=$2", rights, uid)
	s := progressionSession(db, uid, CreateTestCharacter(t, db, uid, "hunter"))
	s.server.erupeConfig.GameplayOptions.MaximumNP = 100000
	s.server.erupeConfig.GameplayOptions.BoostTimeDuration = 7200
	s.server.erupeConfig.GameplayOptions.DailyQuestAllowance = 1
	s.sessionStart = TimeAdjusted().Unix()
	s.courses, _ = mhfcourse.GetCourseStruct(rights, nil)
	return s
}

func perkReply(t *testing.T, s *Session, success bool) []byte {
	t.Helper()
	if len(s.sendPackets) != 1 {
		t.Fatal("expected one reply")
	}
	_, code, b := parseAckBufData(t, (<-s.sendPackets).data)
	if (code == 0) != success {
		t.Fatalf("response code %d, want success=%v", code, success)
	}
	return b
}

func TestPerkWeeklyAndAnnualStamps(t *testing.T) {
	db := SetupTestDB(t)
	check := func(s *Session, kind string) uint16 {
		handleMsgMhfCheckWeeklyStamp(s, &mhfpacket.MsgMhfCheckWeeklyStamp{StampType: kind})
		return binary.BigEndian.Uint16(perkReply(t, s, true))
	}
	for _, tc := range []struct {
		rights uint32
		hl, ex uint16
	}{{0, 0, 0}, {4, 1, 0}, {8, 0, 1}, {12, 1, 1}, {1 << 9, 1, 1}, {1 << 26, 1, 1}} {
		s := perkSession(t, db, tc.rights)
		for _, kind := range []string{"hl", "ex"} {
			want := tc.hl
			if kind == "ex" {
				want = tc.ex
			}
			if a, b := check(s, kind), check(s, kind); a != want || b != want {
				t.Errorf("rights=%d %s first and repeat totals=%d,%d want %d", tc.rights, kind, a, b, want)
			}
		}
	}
}

func TestPerkStampRedemption(t *testing.T) {
	db := SetupTestDB(t)
	s := perkSession(t, db, 4)
	db.MustExec("INSERT INTO stamps(character_id,hl_total) VALUES($1,7)", s.charID)
	exchange := func(typ uint8, ok bool) {
		t.Helper()
		handleMsgMhfExchangeWeeklyStamp(s, &mhfpacket.MsgMhfExchangeWeeklyStamp{StampType: "hl", ExchangeType: typ})
		perkReply(t, s, ok)
	}
	check := func(wantTotal, wantUsed uint16) {
		t.Helper()
		n, used, err := s.server.stampRepo.GetTotals(s.charID, "hl")
		if err != nil || n != wantTotal || used != wantUsed {
			t.Fatalf("stamps %d/%d want %d/%d, err=%v", n, used, wantTotal, wantUsed, err)
		}
	}
	exchange(0, false)
	exchange(10, false)
	check(7, 0)
	if len(giftItems(t, s)) != 0 {
		t.Fatal("unearned ticket")
	}
	db.MustExec("UPDATE stamps SET hl_total=8 WHERE character_id=$1", s.charID)
	db.MustExec("UPDATE warehouse SET item10=$1 WHERE character_id=$2", []byte{0, 1, 0, 0}, s.charID)
	exchange(0, false)
	check(8, 0)
	db.MustExec("UPDATE warehouse SET item10=NULL WHERE character_id=$1", s.charID)
	exchange(0, true)
	exchange(0, false)
	check(8, 8)
	if gifts := giftItems(t, s); len(gifts) != 1 || gifts[0].Quantity != 5 || gifts[0].Item.ItemID != 1630 {
		t.Fatalf("got %v", gifts)
	}
	db.MustExec("UPDATE stamps SET hl_total=48,hl_redeemed=48 WHERE character_id=$1", s.charID)
	exchange(10, true)
	exchange(10, false)
	check(0, 0)
	if len(giftItems(t, s)) != 2 {
		t.Fatal("missing yearly reward")
	}
}

func TestPerkDailyAndMonthly(t *testing.T) {
	db := SetupTestDB(t)
	for _, tc := range []struct {
		rights uint32
		want   int
	}{{0, 1}, {4, 4}, {8, 2}, {12, 5}} {
		s := perkSession(t, db, tc.rights)
		for i := 0; i < 2; i++ {
			handleMsgMhfCheckDailyCafepoint(s, &mhfpacket.MsgMhfCheckDailyCafepoint{})
			if got := perkReply(t, s, true)[0]; got != byte(1-i) {
				t.Errorf("daily attempt %d got %d", i, got)
			}
			if got, err := readCharacterInt(s, "netcafe_points"); err != nil || got != tc.want {
				t.Errorf("rights=%d got %d NP want %d err=%v", tc.rights, got, tc.want, err)
			}
			for typ, allowed := range []bool{true, tc.rights&4 != 0, tc.rights&8 != 0, false} {
				handleMsgMhfAcquireMonthlyItem(s, &mhfpacket.MsgMhfAcquireMonthlyItem{Unk0: uint8(typ)})
				if got := rewardAck(t, s); got != (i == 0 && allowed) {
					t.Errorf("rights=%d monthly type=%d attempt=%d got %v", tc.rights, typ, i, got)
				}
			}
		}
		db.MustExec("UPDATE characters SET daily_time=now()-interval '2 days' WHERE id=$1", s.charID)
		handleMsgMhfGetEtcPoints(s, &mhfpacket.MsgMhfGetEtcPoints{})
		if got := binary.BigEndian.Uint32(perkReply(t, s, true)[5:]); got != 1 {
			t.Errorf("status query erased remaining daily allowance: %d", got)
		}
	}
}

func TestPerkAllowanceBounds(t *testing.T) {
	db := SetupTestDB(t)
	s := perkSession(t, db, 0)
	update := func(delta int16, want bool) {
		t.Helper()
		handleMsgMhfUpdateEtcPoint(s, &mhfpacket.MsgMhfUpdateEtcPoint{PointType: 1, Delta: delta})
		if got := rewardAck(t, s); got != want {
			t.Errorf("delta %d success=%v want %v", delta, got, want)
		}
	}
	update(1, false)
	handleMsgMhfCheckDailyCafepoint(s, &mhfpacket.MsgMhfCheckDailyCafepoint{})
	perkReply(t, s, true)
	update(1, false)
	update(-1, true)
	update(-1, false)
	update(1, true)
	if n, err := readCharacterInt(s, "daily_quests"); err != nil || n != 1 {
		t.Errorf("daily remaining %d err %v", n, err)
	}
}

func TestPerkCafeCourseChange(t *testing.T) {
	db := SetupTestDB(t)
	createCafeBonus(t, db, 1, 1800, 17, 0, 50)
	s := perkSession(t, db, 0)
	s.sessionStart -= 3600
	setRights := func(rights int) {
		db.MustExec("UPDATE users SET rights=$1 WHERE id=$2", rights, s.userID)
		updateRights(s)
		<-s.sendPackets
	}
	setRights(1 << 26)
	handleMsgMhfPostCafeDurationBonusReceived(s, &mhfpacket.MsgMhfPostCafeDurationBonusReceived{CafeBonusID: []uint32{1}})
	if rewardAck(t, s) {
		t.Error("counted prior play without a cafe course")
	}
	s.cafeStart -= 300
	setRights(1 << 9)
	if seconds, _, err := s.server.cafeRepo.Duration(s.charID, 0); err != nil || seconds < min(int64(300), TimeAdjusted().Unix()-TimeWeekStart().Unix()) || seconds > 305 {
		t.Errorf("saved duration %d err %v", seconds, err)
	}
	if hasCafeCourse(s) {
		t.Fatal("N-only session counted as a cafe")
	}
}

func TestPerkCafeBonusClaims(t *testing.T) {
	db := SetupTestDB(t)
	createCafeBonus(t, db, 1, 1800, 17, 0, 50)
	createCafeBonus(t, db, 2, 3600, 17, 0, 100)
	post := func(s *Session, ok bool, ids ...uint32) {
		t.Helper()
		handleMsgMhfPostCafeDurationBonusReceived(s, &mhfpacket.MsgMhfPostCafeDurationBonusReceived{CafeBonusID: ids})
		if got := rewardAck(t, s); got != ok {
			t.Fatalf("claim %v accepted=%v want %v", ids, got, ok)
		}
	}
	noCafe := perkSession(t, db, 0)
	db.MustExec("UPDATE characters SET cafe_time=3600 WHERE id=$1", noCafe.charID)
	post(noCafe, false, 1)
	s := perkSession(t, db, 1<<26)
	post(s, false, 1)
	db.MustExec("UPDATE characters SET cafe_time=1800 WHERE id=$1", s.charID)
	post(s, false, 1, 2)
	post(s, false, 1, 1)
	post(s, false, 1, 999)
	db.MustExec("ALTER TABLE cafe_accepted ADD CONSTRAINT reject_bonus CHECK (false)")
	defer db.MustExec("ALTER TABLE cafe_accepted DROP CONSTRAINT IF EXISTS reject_bonus")
	post(s, false, 1)
	db.MustExec("ALTER TABLE cafe_accepted DROP CONSTRAINT reject_bonus")
	if got, _ := readCharacterInt(s, "netcafe_points"); got != 0 {
		t.Fatalf("failed claim credited %d", got)
	}
	var wg sync.WaitGroup
	var sessions []*Session
	for range 4 {
		other := progressionSession(db, s.userID, s.charID)
		other.courses = s.courses
		other.sessionStart = s.sessionStart
		other.server.erupeConfig.GameplayOptions.MaximumNP = 100000
		sessions = append(sessions, other)
		wg.Go(func() {
			handleMsgMhfPostCafeDurationBonusReceived(other, &mhfpacket.MsgMhfPostCafeDurationBonusReceived{CafeBonusID: []uint32{1}})
		})
	}
	wg.Wait()
	accepted := 0
	for _, v := range sessions {
		if rewardAck(t, v) {
			accepted++
		}
	}
	if got, _ := readCharacterInt(s, "netcafe_points"); got != 50 || accepted != 1 {
		t.Fatalf("concurrent claims accepted=%d NP=%d", accepted, got)
	}
	post(s, false, 1)
	db.MustExec("UPDATE characters SET cafe_time=3600,cafe_reset=$1 WHERE id=$2", TimeWeekStart(), s.charID)
	post(s, false, 2)
	handleMsgMhfGetCafeDuration(s, &mhfpacket.MsgMhfGetCafeDuration{})
	if got := binary.BigEndian.Uint32(perkReply(t, s, true)); got > 10 {
		t.Fatalf("stale duration %d", got)
	}
	db.MustExec("UPDATE characters SET cafe_time=3600 WHERE id=$1", s.charID)
	post(s, true, 1, 2)
	if got, _ := readCharacterInt(s, "netcafe_points"); got != 200 {
		t.Fatalf("weekly rollover NP=%d", got)
	}
}

func TestPerkBoostEligibility(t *testing.T) {
	db := SetupTestDB(t)
	s := perkSession(t, db, 0)
	handleMsgMhfGetKeepLoginBoostStatus(s, &mhfpacket.MsgMhfGetKeepLoginBoostStatus{})
	perkReply(t, s, true)
	login := func(week uint8, want bool) {
		t.Helper()
		handleMsgMhfUseKeepLoginBoost(s, &mhfpacket.MsgMhfUseKeepLoginBoost{BoostWeekUsed: week})
		if got := binary.BigEndian.Uint32(perkReply(t, s, true)[1:]); (got > 0) != want {
			t.Fatalf("week %d expiration %d, want active %v", week, got, want)
		}
	}
	cafe := func(want bool) {
		t.Helper()
		handleMsgMhfStartBoostTime(s, &mhfpacket.MsgMhfStartBoostTime{})
		if got := binary.BigEndian.Uint32(perkReply(t, s, true)); (got > 0) != want {
			t.Fatalf("daily expiration %d, want active %v", got, want)
		}
	}
	login(5, false)
	login(0, false)
	cafe(false)
	login(1, true)
	login(1, false)
	s.courses, _ = mhfcourse.GetCourseStruct(1<<26, nil)
	db.MustExec("UPDATE users SET rights=$1 WHERE id=$2", 1<<26, s.userID)
	cafe(false)
	handleMsgMhfGetBoostRight(s, &mhfpacket.MsgMhfGetBoostRight{})
	if right := binary.BigEndian.Uint32(perkReply(t, s, true)); right != 0 {
		t.Errorf("daily boost right %d while weekly active", right)
	}
	db.MustExec("UPDATE login_boost SET expiration=$1 WHERE char_id=$2 AND week_req=1", TimeAdjusted().Add(-time.Minute), s.charID)
	login(1, false)
	cafe(true)
	cafe(false)
	db.MustExec("UPDATE login_boost SET expiration=$1 WHERE char_id=$2 AND week_req=2", TimeWeekStart().Add(-7*24*time.Hour), s.charID)
	login(2, false)
	handleMsgMhfGetKeepLoginBoostStatus(s, &mhfpacket.MsgMhfGetKeepLoginBoostStatus{})
	if perkReply(t, s, true)[8] != 0 {
		t.Error("available login boost while cafe boost active")
	}
}

func TestPerkLoginBoostWeeks(t *testing.T) {
	db := SetupTestDB(t)
	s := perkSession(t, db, 4)
	week := TimeWeekStart()
	prior := week.Add(-28 * 24 * time.Hour)
	db.MustExec("UPDATE characters SET last_login=$1 WHERE id=$2", prior.Unix(), s.charID)
	for i := 1; i <= 5; i++ {
		db.MustExec("INSERT INTO login_boost(char_id,week_req,expiration,reset) VALUES($1,$2,$3,$4)", s.charID, i, prior, time.Time{})
	}
	db.MustExec("UPDATE login_boost SET expiration=$1,reset=$2 WHERE week_req=2", prior.Add(2*time.Hour), prior.Add(7*24*time.Hour))
	if err := s.server.charRepo.UpdateLastLogin(s.charID, TimeAdjusted().Unix()); err != nil {
		t.Fatal(err)
	}
	handleMsgMhfGetKeepLoginBoostStatus(s, &mhfpacket.MsgMhfGetKeepLoginBoostStatus{})
	b := perkReply(t, s, true)
	if b[1] != 1 || b[29] != 0 {
		t.Errorf("missed weeks changed earned or unearned boosts: %x", b)
	}
	var origin time.Time
	if err := db.Get(&origin, "SELECT expiration FROM login_boost WHERE char_id=$1 AND week_req=2", s.charID); err != nil || !origin.Equal(week) {
		t.Errorf("next cycle started %v want %v, err=%v", origin, week, err)
	}
}

func TestPerkStampcardUsesSavedRank(t *testing.T) {
	db := SetupTestDB(t)
	s := perkSession(t, db, 0)
	db.MustExec("UPDATE characters SET hr=1,stampcard=14 WHERE id=$1", s.charID)
	stamp := func(count uint16, want bool) {
		t.Helper()
		handleMsgMhfStampcardStamp(s, &mhfpacket.MsgMhfStampcardStamp{Stamps: count})
		perkReply(t, s, want)
	}
	stamp(1, false)
	doStageTransfer(s, 1, "001Qs001")
	for len(s.sendPackets) > 0 {
		<-s.sendPackets
	}
	handleMsgMhfStampcardStamp(s, &mhfpacket.MsgMhfStampcardStamp{HR: 999, Stamps: 1, Item1: 100, Quantity1: 999})
	perkReply(t, s, true)
	if gifts := giftItems(t, s); len(gifts) != 1 || gifts[0].Item.ItemID != 6164 || gifts[0].Quantity != 1 {
		t.Fatalf("unexpected rank 1 reward: %v", gifts)
	}
	stamp(1, false)
	doStageTransfer(s, 2, "001Qs002")
	for len(s.sendPackets) > 0 {
		<-s.sendPackets
	}
	handleMsgMhfStampcardStamp(s, &mhfpacket.MsgMhfStampcardStamp{HR: 1, Stamps: 30})
	perkReply(t, s, false)
	if got, _ := readCharacterInt(s, "stampcard"); got != 15 {
		t.Errorf("invalid increment left %d stamps", got)
	}
}
