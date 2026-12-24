package channelserver

import (
	"fmt"
	"io"
	"math"
	"time"

	"erupe-ce/common/byteframe"
	"erupe-ce/common/mhfcourse"
	ps "erupe-ce/common/pascalstring"
	cfg "erupe-ce/config"
	"erupe-ce/network/mhfpacket"

	"go.uber.org/zap"
)

func handleMsgMhfAcquireCafeItem(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfAcquireCafeItem)
	if pkt.PointCost == 0 || pkt.PointCost > math.MaxInt32 {
		doAckSimpleFail(s, pkt.AckHandle, nil)
		return
	}
	netcafePoints, err := adjustCharacterInt(s, "netcafe_points", -int(pkt.PointCost))
	if err != nil {
		doAckSimpleFail(s, pkt.AckHandle, nil)
		return
	}
	resp := byteframe.NewByteFrame()
	resp.WriteUint32(uint32(netcafePoints))
	doAckSimpleSucceed(s, pkt.AckHandle, resp.Data())
}

func handleMsgMhfUpdateCafepoint(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfUpdateCafepoint)
	netcafePoints, err := readCharacterInt(s, "netcafe_points")
	if err != nil {
		s.logger.Error("Failed to get netcafe points", zap.Error(err))
	}
	resp := byteframe.NewByteFrame()
	resp.WriteUint32(uint32(netcafePoints))
	doAckSimpleSucceed(s, pkt.AckHandle, resp.Data())
}

func handleMsgMhfCheckDailyCafepoint(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfCheckDailyCafepoint)
	next := TimeMidnight().Add(12 * time.Hour)
	if !TimeAdjusted().Before(next) {
		next = next.Add(24 * time.Hour)
	}
	points := 1
	if mhfcourse.CourseExists(2, s.courses) {
		points += 3
	}
	if mhfcourse.CourseExists(3, s.courses) {
		points++
	}
	opts := s.server.erupeConfig.GameplayOptions
	granted, err := s.server.charRepo.ClaimDailyCafe(s.charID, next, opts.BonusQuestAllowance, opts.DailyQuestAllowance, points, opts.MaximumNP)
	if err != nil {
		s.logger.Error("Failed to claim daily benefits", zap.Error(err))
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteBool(granted)
	if granted {
		bf.WriteUint32(5) // Bond points
		bf.WriteUint32(opts.BonusQuestAllowance)
		bf.WriteUint32(opts.DailyQuestAllowance)
	} else {
		bf.WriteBytes(make([]byte, 12))
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func hasCafeCourse(s *Session) bool {
	const officialCafe, combinedCafe, nCourse = 26, 30, 9
	return mhfcourse.CourseExists(officialCafe, s.courses) || (mhfcourse.CourseExists(combinedCafe, s.courses) && !mhfcourse.CourseExists(nCourse, s.courses))
}

func cafeSessionSeconds(s *Session) int64 {
	if s.sessionStart <= 0 || !hasCafeCourse(s) {
		return 0
	}
	return max(0, TimeAdjusted().Unix()-max(s.sessionStart, s.cafeStart, TimeWeekStart().Unix()))
}

func handleMsgMhfGetCafeDuration(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetCafeDuration)
	cafeTime, cafeReset, err := s.server.cafeRepo.Duration(s.charID, 0)
	if err != nil {
		s.logger.Error("Failed to read cafe duration", zap.Error(err))
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	cafeTime += cafeSessionSeconds(s)
	bf := byteframe.NewByteFrame()
	bf.WriteUint32(uint32(cafeTime))
	if s.server.erupeConfig.RealClientMode >= cfg.ZZ {
		bf.WriteUint16(0)
		ps.Uint16(bf, fmt.Sprintf(s.I18n().cafe.reset, int(cafeReset.Month()), cafeReset.Day()), true)
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

// CafeBonus represents a cafe duration bonus reward entry.
type CafeBonus struct {
	ID       uint32 `db:"id"`
	TimeReq  uint32 `db:"time_req"`
	ItemType uint32 `db:"item_type"`
	ItemID   uint32 `db:"item_id"`
	Quantity uint32 `db:"quantity"`
	Claimed  bool   `db:"claimed"`
}

func handleMsgMhfGetCafeDurationBonusInfo(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetCafeDurationBonusInfo)

	bonuses, err := s.server.cafeRepo.GetBonuses(s.charID)
	if err != nil {
		s.logger.Error("Error getting cafebonus", zap.Error(err))
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	bf := byteframe.NewByteFrame()
	for _, cb := range bonuses {
		bf.WriteUint32(cb.TimeReq)
		bf.WriteUint32(cb.ItemType)
		bf.WriteUint32(cb.ItemID)
		bf.WriteUint32(cb.Quantity)
		bf.WriteBool(cb.Claimed)
	}
	resp := byteframe.NewByteFrame()
	resp.WriteUint32(0)
	resp.WriteUint32(uint32(TimeAdjusted().Unix()))
	resp.WriteUint32(uint32(len(bonuses)))
	resp.WriteBytes(bf.Data())
	doAckBufSucceed(s, pkt.AckHandle, resp.Data())
}

func handleMsgMhfReceiveCafeDurationBonus(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfReceiveCafeDurationBonus)
	bf := byteframe.NewByteFrame()
	bf.WriteUint32(0)
	claimable, err := s.server.cafeRepo.GetClaimable(s.charID, cafeSessionSeconds(s))
	if err != nil || !hasCafeCourse(s) {
		doAckBufSucceed(s, pkt.AckHandle, bf.Data())
	} else {
		for _, cb := range claimable {
			bf.WriteUint32(cb.ID)
			bf.WriteUint32(cb.ItemType)
			bf.WriteUint32(cb.ItemID)
			bf.WriteUint32(cb.Quantity)
		}
		_, _ = bf.Seek(0, io.SeekStart)
		bf.WriteUint32(uint32(len(claimable)))
		doAckBufSucceed(s, pkt.AckHandle, bf.Data())
	}
}

func handleMsgMhfPostCafeDurationBonusReceived(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfPostCafeDurationBonusReceived)
	if !hasCafeCourse(s) || len(pkt.CafeBonusID) == 0 {
		doAckSimpleFail(s, pkt.AckHandle, nil)
		return
	}
	if err := s.server.cafeRepo.ClaimBonuses(s.charID, pkt.CafeBonusID, cafeSessionSeconds(s), s.server.erupeConfig.GameplayOptions.MaximumNP); err != nil {
		s.logger.Warn("Failed to claim cafe duration bonus", zap.Error(err))
		doAckSimpleFail(s, pkt.AckHandle, nil)
		return
	}
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}

func handleMsgMhfStartBoostTime(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfStartBoostTime)
	options := s.server.erupeConfig.GameplayOptions
	if options.DisableBoostTime || !hasCafeCourse(s) {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	until, err := s.server.eventRepo.ActivateBoost(s.charID, 0, time.Duration(options.BoostTimeDuration)*time.Second)
	if err != nil || until.IsZero() {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint32(uint32(until.Unix()))
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfGetBoostTime(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetBoostTime)
	doAckBufSucceed(s, pkt.AckHandle, []byte{})
}

func handleMsgMhfGetBoostTimeLimit(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetBoostTimeLimit)
	bf := byteframe.NewByteFrame()
	boostLimit, err := s.server.charRepo.ReadTime(s.charID, "boost_time", time.Time{})
	// Return 0 when disabled, on read error, when boost_time is unset,
	// or when boost_time is already in the past. A naked uint32() cast
	// on a pre-1970 int64 wraps to a huge future-looking timestamp the
	// client interprets as permanently active (see the year-1906 rows
	// left behind by the pre-#187 bug). Harmonise with GetBoostRight
	// so the two handlers always agree on the same row.
	if err != nil || !hasCafeCourse(s) || s.server.erupeConfig.GameplayOptions.DisableBoostTime ||
		boostLimit.IsZero() || !boostLimit.After(TimeAdjusted()) {
		bf.WriteUint32(0)
	} else {
		bf.WriteUint32(uint32(boostLimit.Unix()))
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfGetBoostRight(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetBoostRight)
	if s.server.erupeConfig.GameplayOptions.DisableBoostTime || !hasCafeCourse(s) {
		doAckBufSucceed(s, pkt.AckHandle, []byte{0x00, 0x00, 0x00, 0x00})
		return
	}
	boostLimit, err := s.server.charRepo.ReadTime(s.charID, "boost_time", time.Time{})
	if err != nil {
		doAckBufSucceed(s, pkt.AckHandle, []byte{0x00, 0x00, 0x00, 0x00})
		return
	}
	if boostLimit.After(TimeAdjusted()) {
		doAckBufSucceed(s, pkt.AckHandle, []byte{0x00, 0x00, 0x00, 0x01})
	} else if !boostLimit.Add(-time.Duration(s.server.erupeConfig.GameplayOptions.BoostTimeDuration) * time.Second).Before(TimeMidnight()) {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
	} else if active, err := s.server.eventRepo.HasActiveLoginBoost(s.charID, TimeAdjusted()); err != nil || active {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
	} else {
		doAckBufSucceed(s, pkt.AckHandle, []byte{0x00, 0x00, 0x00, 0x02})
	}
}

func handleMsgMhfPostBoostTimeQuestReturn(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfPostBoostTimeQuestReturn)
	doAckSimpleSucceed(s, pkt.AckHandle, []byte{0x00, 0x00, 0x00, 0x00})
}

func handleMsgMhfPostBoostTime(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfPostBoostTime)
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}

func handleMsgMhfPostBoostTimeLimit(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfPostBoostTimeLimit)
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}
