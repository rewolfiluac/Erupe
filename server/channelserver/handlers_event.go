package channelserver

import (
	"erupe-ce/common/token"
	cfg "erupe-ce/config"
	"math"
	"time"

	"erupe-ce/common/byteframe"
	"erupe-ce/network/mhfpacket"
	"go.uber.org/zap"
)

// Event represents an in-game event entry.
type Event struct {
	EventType    uint16
	Unk1         uint16
	Unk2         uint16
	Unk3         uint16
	Unk4         uint16
	Unk5         uint32
	Unk6         uint32
	QuestFileIDs []uint16
}

func handleMsgMhfEnumerateEvent(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEnumerateEvent)
	bf := byteframe.NewByteFrame()

	events := []Event{}

	bf.WriteUint8(uint8(len(events)))
	for _, event := range events {
		bf.WriteUint16(event.EventType)
		bf.WriteUint16(event.Unk1)
		bf.WriteUint16(event.Unk2)
		bf.WriteUint16(event.Unk3)
		bf.WriteUint16(event.Unk4)
		bf.WriteUint32(event.Unk5)
		bf.WriteUint32(event.Unk6)
		if event.EventType == 2 {
			bf.WriteUint8(uint8(len(event.QuestFileIDs)))
			for _, qf := range event.QuestFileIDs {
				bf.WriteUint16(qf)
			}
		}
	}

	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

type activeFeature struct {
	StartTime      time.Time `db:"start_time"`
	ActiveFeatures uint32    `db:"featured"`
}

func handleMsgMhfGetWeeklySchedule(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetWeeklySchedule)

	var features []activeFeature
	times := []time.Time{
		TimeMidnight().Add(-24 * time.Hour),
		TimeMidnight(),
		TimeMidnight().Add(24 * time.Hour),
	}

	for _, t := range times {
		temp, err := s.server.eventRepo.GetFeatureWeapon(t)
		if err != nil || temp.StartTime.IsZero() {
			weapons := token.RNG.Intn(s.server.erupeConfig.GameplayOptions.MaxFeatureWeapons-s.server.erupeConfig.GameplayOptions.MinFeatureWeapons+1) + s.server.erupeConfig.GameplayOptions.MinFeatureWeapons
			temp = generateFeatureWeapons(weapons, s.server.erupeConfig.RealClientMode)
			temp.StartTime = t
			if err := s.server.eventRepo.InsertFeatureWeapon(temp.StartTime, temp.ActiveFeatures); err != nil {
				s.logger.Error("Failed to insert feature weapon", zap.Error(err))
			}
		}
		features = append(features, temp)
	}

	bf := byteframe.NewByteFrame()
	bf.WriteUint8(uint8(len(features)))
	bf.WriteUint32(uint32(TimeAdjusted().Add(-5 * time.Minute).Unix()))
	for _, feature := range features {
		bf.WriteUint32(uint32(feature.StartTime.Unix()))
		bf.WriteUint32(feature.ActiveFeatures)
		bf.WriteUint16(0)
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func generateFeatureWeapons(count int, mode cfg.Mode) activeFeature {
	_max := 14
	if mode < cfg.ZZ {
		_max = 13
	}
	if mode < cfg.G10 {
		_max = 12
	}
	if mode < cfg.GG {
		_max = 11
	}
	if count > _max {
		count = _max
	}
	nums := make([]int, 0)
	var result int
	for len(nums) < count {
		num := token.RNG.Intn(_max)
		exist := false
		for _, v := range nums {
			if v == num {
				exist = true
				break
			}
		}
		if !exist {
			nums = append(nums, num)
		}
	}
	for _, num := range nums {
		result += int(math.Pow(2, float64(num)))
	}
	return activeFeature{ActiveFeatures: uint32(result)}
}

type loginBoost struct {
	WeekReq    uint8 `db:"week_req"`
	WeekCount  uint8
	Active     bool
	Expiration time.Time `db:"expiration"`
	Reset      time.Time `db:"reset"`
}

func (b loginBoost) status(now time.Time) loginBoost {
	if !b.Reset.IsZero() {
		b.Active = true
		b.WeekCount = 0
		return b
	}
	firstWeek := b.Expiration
	weeks := (now.Unix()-firstWeek.Unix())/secsPerWeek + 1
	if firstWeek.After(now) || firstWeek.IsZero() {
		weeks = 0
	}
	b.WeekCount = uint8(min(weeks, int64(b.WeekReq)))
	b.Active = b.WeekCount == b.WeekReq
	return b
}

func handleMsgMhfGetKeepLoginBoostStatus(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetKeepLoginBoostStatus)
	if s.server.erupeConfig.GameplayOptions.DisableLoginBoost {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 35))
		return
	}
	boosts, daily, err := s.server.eventRepo.GetLoginBoosts(s.charID)
	if err != nil || len(boosts) != 5 {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 35))
		return
	}
	bf := byteframe.NewByteFrame()
	now := TimeAdjusted()
	for _, b := range boosts {
		boost := b.status(now)
		bf.WriteUint8(boost.WeekReq)
		bf.WriteBool(boost.Active && !daily.After(now))
		bf.WriteUint8(boost.WeekCount)
		if boost.Reset.IsZero() {
			bf.WriteUint32(0)
		} else {
			bf.WriteUint32(uint32(boost.Expiration.Unix()))
		}
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfUseKeepLoginBoost(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfUseKeepLoginBoost)
	durations := [...]time.Duration{0, 2, 4, 2, 3, 4}
	week := pkt.BoostWeekUsed
	if s.server.erupeConfig.GameplayOptions.DisableLoginBoost || week < 1 || int(week) >= len(durations) {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 5))
		return
	}
	until, err := s.server.eventRepo.ActivateBoost(s.charID, week, durations[week]*time.Hour)
	if err != nil || until.IsZero() {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 5))
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint8(0)
	bf.WriteUint32(uint32(until.Unix()))
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfGetRestrictionEvent(s *Session, p mhfpacket.MHFPacket) {} // stub: unimplemented

func handleMsgMhfSetRestrictionEvent(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfSetRestrictionEvent)
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}
