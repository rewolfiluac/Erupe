package channelserver

import (
	"erupe-ce/common/byteframe"
	"erupe-ce/common/mhfcourse"
	"erupe-ce/common/mhfitem"
	cfg "erupe-ce/config"
	"erupe-ce/network/mhfpacket"

	"go.uber.org/zap"
)

func handleMsgMhfEnumeratePrice(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEnumeratePrice)
	bf := byteframe.NewByteFrame()

	bf.WriteUint16(uint16(len(enumeratePriceLB)))
	for _, lb := range enumeratePriceLB {
		bf.WriteUint16(lb.Unk0)
		bf.WriteUint16(lb.Unk1)
		bf.WriteUint32(lb.Unk2)
	}
	bf.WriteUint16(uint16(len(enumeratePriceWanted)))
	for _, wanted := range enumeratePriceWanted {
		bf.WriteUint32(wanted.Unk0)
		bf.WriteUint32(wanted.Unk1)
		bf.WriteUint32(wanted.Unk2)
		bf.WriteUint16(wanted.Unk3)
		bf.WriteUint16(wanted.Unk4)
		bf.WriteUint16(wanted.Unk5)
		bf.WriteUint16(wanted.Unk6)
		bf.WriteUint16(wanted.Unk7)
		bf.WriteUint16(wanted.Unk8)
		bf.WriteUint16(wanted.Unk9)
	}
	bf.WriteUint8(uint8(len(enumeratePriceGZ)))
	for _, gz := range enumeratePriceGZ {
		bf.WriteUint16(gz.Unk0)
		bf.WriteUint16(gz.Gz)
		bf.WriteUint16(gz.Unk1)
		bf.WriteUint16(gz.Unk2)
		bf.WriteUint16(gz.MonID)
		bf.WriteUint16(gz.Unk3)
		bf.WriteUint8(gz.Unk4)
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfGetExtraInfo(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetExtraInfo)
	// TODO: response structure unknown; fail ACK prevents softlock without misleading client
	doAckBufFail(s, pkt.AckHandle, nil)
}

func userGetItems(s *Session) []mhfitem.MHFItemStack {
	var items []mhfitem.MHFItemStack
	data, err := s.server.userRepo.GetItemBox(s.userID)
	if err != nil {
		s.logger.Warn("Failed to load user item box", zap.Error(err))
	}
	if len(data) > 0 {
		box := byteframe.NewByteFrameFromBytes(data)
		numStacks := box.ReadUint16()
		box.ReadUint16() // Unused
		for i := 0; i < int(numStacks); i++ {
			items = append(items, mhfitem.ReadWarehouseItem(box))
		}
	}
	return items
}

func handleMsgMhfEnumerateUnionItem(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEnumerateUnionItem)
	items := userGetItems(s)
	bf := byteframe.NewByteFrame()
	bf.WriteBytes(mhfitem.SerializeWarehouseItems(items))
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfUpdateUnionItem(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfUpdateUnionItem)
	newStacks := mhfitem.DiffItemStacks(userGetItems(s), pkt.UpdatedItems)
	if err := s.server.userRepo.SetItemBox(s.userID, mhfitem.SerializeWarehouseItems(newStacks)); err != nil {
		s.logger.Error("Failed to update union item box", zap.Error(err))
	}
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}

func handleMsgMhfGetCogInfo(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfGetCogInfo)
	// TODO: response structure unknown; fail ACK prevents softlock without misleading client
	doAckBufFail(s, pkt.AckHandle, nil)
}

func hasStampCourse(s *Session, kind string) bool {
	if kind != "hl" && kind != "ex" {
		return false
	}
	return mhfcourse.CourseExists(30, s.courses) || mhfcourse.CourseExists(26, s.courses) || mhfcourse.CourseExists(9, s.courses) ||
		(kind == "hl" && mhfcourse.CourseExists(2, s.courses)) || (kind == "ex" && mhfcourse.CourseExists(3, s.courses))
}

func handleMsgMhfCheckWeeklyStamp(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfCheckWeeklyStamp)
	if !hasStampCourse(s, pkt.StampType) {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 14))
		return
	}
	total, redeemed, updated, err := s.server.stampRepo.CheckWeekly(s.charID, pkt.StampType)
	if err != nil {
		s.logger.Warn("Failed to check weekly stamp", zap.Error(err))
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint16(total)
	bf.WriteUint16(redeemed)
	if updated {
		bf.WriteUint16(1)
	} else {
		bf.WriteUint16(0)
	}
	bf.WriteUint16(0)
	bf.WriteUint16(0)
	bf.WriteUint32(uint32(TimeWeekStart().Unix()))
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func stampTicket(kind string, yearly bool) mhfitem.MHFItemStack {
	if yearly {
		return mhfitem.MHFItemStack{Item: mhfitem.MHFItem{ItemID: 2210}, Quantity: 1}
	}
	if kind == "hl" {
		return mhfitem.MHFItemStack{Item: mhfitem.MHFItem{ItemID: 1630}, Quantity: 5}
	}
	return mhfitem.MHFItemStack{Item: mhfitem.MHFItem{ItemID: 1631}, Quantity: 5}
}

func handleMsgMhfExchangeWeeklyStamp(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfExchangeWeeklyStamp)
	yearly := pkt.ExchangeType == 10
	if !hasStampCourse(s, pkt.StampType) || (yearly && !hasStampCourse(s, "hl")) {
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	var total, redeemed uint16
	var err error
	if yearly {
		total, redeemed, err = s.server.stampRepo.ExchangeYearly(s.charID)
	} else {
		total, redeemed, err = s.server.stampRepo.Exchange(s.charID, pkt.StampType)
	}
	if err != nil {
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	ticket := stampTicket(pkt.StampType, yearly)
	bf := byteframe.NewByteFrame()
	bf.WriteUint16(total)
	bf.WriteUint16(redeemed)
	bf.WriteUint16(0)
	bf.WriteUint16(ticket.Item.ItemID)
	bf.WriteUint16(ticket.Quantity)
	bf.WriteUint32(uint32(TimeWeekStart().Unix()))
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

type stampcardResult struct {
	hr, gr, stamps, tier uint16
	gift                 mhfitem.MHFItemStack
}

// Use the server's rank table, including for clients that send their own item fields.
func stampcardGift(hr, tier uint16) mhfitem.MHFItemStack {
	rewards := [...]struct{ minHR, item1, qty1, item2, qty2 uint16 }{
		{0, 6164, 1, 6164, 2},
		{50, 6164, 2, 6164, 3},
		{100, 6164, 3, 5392, 1},
		{300, 5392, 1, 5392, 3},
		{999, 5392, 1, 5392, 4},
	}
	selected := rewards[0]
	for _, row := range rewards[1:] {
		if hr < row.minHR {
			break
		}
		selected = row
	}
	item, qty := selected.item1, selected.qty1
	if tier == 2 {
		item, qty = selected.item2, selected.qty2
	}
	return mhfitem.MHFItemStack{Item: mhfitem.MHFItem{ItemID: item}, Quantity: qty}
}

func handleMsgMhfStampcardStamp(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfStampcardStamp)
	if pkt.Stamps > 0 {
		s.Lock()
		ready := s.questStampReady
		s.questStampReady = false
		s.Unlock()
		if !ready {
			doAckBufFail(s, pkt.AckHandle, nil)
			return
		}
	}
	result, err := s.server.stampRepo.StampCard(s.charID, pkt.Stamps)
	if err != nil {
		if pkt.Stamps > 0 {
			s.Lock()
			s.questStampReady = true
			s.Unlock()
		}
		doAckBufFail(s, pkt.AckHandle, nil)
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint16(result.hr)
	if s.server.erupeConfig.RealClientMode >= cfg.G1 {
		bf.WriteUint16(result.gr)
	}
	bf.WriteUint16(result.stamps - pkt.Stamps)
	bf.WriteUint16(result.stamps)
	bf.WriteUint16(result.tier)
	switch result.tier {
	case 1:
		bf.WriteUint16(pkt.Reward1)
	case 2:
		bf.WriteUint16(pkt.Reward2)
	default:
		bf.WriteUint16(0)
	}
	bf.WriteUint16(result.gift.Item.ItemID)
	bf.WriteUint16(result.gift.Quantity)
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfStampcardPrize(s *Session, p mhfpacket.MHFPacket) {} // stub: unimplemented
