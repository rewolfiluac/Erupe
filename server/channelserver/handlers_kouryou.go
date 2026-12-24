package channelserver

import (
	"math"
	"time"

	"erupe-ce/common/byteframe"
	cfg "erupe-ce/config"
	"erupe-ce/network/mhfpacket"

	"go.uber.org/zap"
)

func handleMsgMhfAddKouryouPoint(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfAddKouryouPoint)
	requiredGR := uint32(899)
	if s.server.erupeConfig.RealClientMode >= cfg.ZZ {
		requiredGR = 999
	}
	if pkt.KouryouPoints == 0 || pkt.KouryouPoints > math.MaxInt32 {
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	points, err := s.server.charRepo.AddKouryouPoints(s.charID, pkt.KouryouPoints, requiredGR)
	if err != nil {
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	resp := byteframe.NewByteFrame()
	resp.WriteUint32(uint32(points))
	doAckBufSucceed(s, pkt.AckHandle, resp.Data())
}

func handleMsgMhfGetKouryouPoint(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetKouryouPoint)
	points, err := readCharacterInt(s, "kouryou_point")
	if err != nil {
		s.logger.Error("Failed to get kouryou_point from db",
			zap.Error(err),
			zap.Uint32("charID", s.charID),
		)
	} else {
		s.logger.Debug("Retrieved Koryo points",
			zap.Uint32("charID", s.charID),
			zap.Int("points", points),
		)
	}
	resp := byteframe.NewByteFrame()
	resp.WriteUint32(uint32(points))
	doAckBufSucceed(s, pkt.AckHandle, resp.Data())
}

func handleMsgMhfExchangeKouryouPoint(s *Session, p mhfpacket.MHFPacket) {
	// spent at the guildmaster, 10000 a roll
	pkt := p.(*mhfpacket.MsgMhfExchangeKouryouPoint)
	saveStart := time.Now()

	s.logger.Debug("Exchanging Koryo points",
		zap.Uint32("charID", s.charID),
		zap.Uint32("points_to_spend", pkt.KouryouPoints),
	)

	if pkt.KouryouPoints == 0 || pkt.KouryouPoints > math.MaxInt32 {
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	points, err := adjustCharacterInt(s, "kouryou_point", -int(pkt.KouryouPoints))
	if err != nil {
		s.logger.Error("Failed to exchange Koryo points",
			zap.Error(err),
			zap.Uint32("charID", s.charID),
			zap.Uint32("points_to_spend", pkt.KouryouPoints),
		)
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	saveDuration := time.Since(saveStart)
	s.logger.Info("Koryo points exchanged successfully",
		zap.Uint32("charID", s.charID),
		zap.Uint32("points_spent", pkt.KouryouPoints),
		zap.Int("remaining_points", points),
		zap.Duration("duration", saveDuration),
	)

	resp := byteframe.NewByteFrame()
	resp.WriteUint32(uint32(points))
	doAckBufSucceed(s, pkt.AckHandle, resp.Data())
}
