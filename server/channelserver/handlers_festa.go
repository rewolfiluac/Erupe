package channelserver

import (
	"database/sql"
	"errors"
	"sort"
	"time"

	"erupe-ce/common/byteframe"
	ps "erupe-ce/common/pascalstring"
	"erupe-ce/common/token"
	cfg "erupe-ce/config"
	"erupe-ce/network/mhfpacket"

	"go.uber.org/zap"
)

func handleMsgMhfSaveMezfesData(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfSaveMezfesData)
	saveCharacterData(s, pkt.AckHandle, "mezfes", pkt.RawDataPayload, 4096)
}

func handleMsgMhfLoadMezfesData(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfLoadMezfesData)
	loadCharacterData(s, pkt.AckHandle, "mezfes",
		[]byte{0x00, 0x00, 0x00, 0x00, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00})
}

// Festa timing constants (all values in seconds)
const (
	festaIDSentinel     = uint32(0xDEADBEEF)
	festaVotingDuration = 9000    // 150 min voting window
	festaRewardDuration = 1240200 // ~14.35 days reward period
	festaEventLifespan  = 2977200 // ~34.5 days total event window
)

func festaTimestamps(start uint32) []uint32 {
	endHunt := start + 2*secsPerWeek
	rewards := endHunt + festaVotingDuration
	return []uint32{start, start + secsPerWeek, endHunt, rewards, rewards + festaRewardDuration}
}

func debugFestaStart(override uint32) uint32 {
	return uint32(TimeMidnight().Unix()) - (override-1)*secsPerWeek
}

func generateFestaTimestamps(s *Session, start uint32, debug bool) []uint32 {
	if debug && start >= 1 && start <= 3 {
		return festaTimestamps(debugFestaStart(start))
	}
	start, err := s.server.festaService.EnsureActiveEvent(start, TimeAdjusted(), TimeMidnight().Add(24*time.Hour))
	if err != nil {
		s.logger.Error("Failed to ensure active festa event", zap.Error(err))
	}
	return festaTimestamps(start)
}

// FestaTrial represents a festa trial/challenge entry.
type FestaTrial struct {
	ID        uint32        `db:"id"`
	Objective uint16        `db:"objective"`
	GoalID    uint32        `db:"goal_id"`
	TimesReq  uint16        `db:"times_req"`
	Locale    uint16        `db:"locale_req"`
	Reward    uint16        `db:"reward"`
	Monopoly  FestivalColor `db:"monopoly"`
	Unk       uint16
}

// FestaReward represents a festa reward entry.
type FestaReward struct {
	Unk0     uint8
	Unk1     uint8
	ItemType uint16
	Quantity uint16
	ItemID   uint16
	MinHR    uint16 // Minimum Hunter Rank to receive this reward
	MinSR    uint16 // Minimum Skill Rank (max across weapon types) to receive this reward
	MinGR    uint8  // Minimum G Rank to receive this reward
}

func handleMsgMhfInfoFesta(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfInfoFesta)
	bf := byteframe.NewByteFrame()

	id, start := festaIDSentinel, uint32(0)
	events, err := s.server.festaRepo.GetFestaEvents()
	if err != nil {
		s.logger.Error("Failed to query festa schedule", zap.Error(err))
	} else {
		for _, e := range events {
			id = e.ID
			start = e.StartTime
		}
	}

	var timestamps []uint32
	if s.server.erupeConfig.DebugOptions.FestaOverride >= 0 {
		if s.server.erupeConfig.DebugOptions.FestaOverride == 0 {
			doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
			return
		}
		timestamps = generateFestaTimestamps(s, uint32(s.server.erupeConfig.DebugOptions.FestaOverride), true)
	} else {
		timestamps = generateFestaTimestamps(s, start, false)
	}

	if timestamps[0] > uint32(TimeAdjusted().Unix()) {
		doAckBufSucceed(s, pkt.AckHandle, make([]byte, 4))
		return
	}

	blueSouls, err := s.server.festaRepo.GetTeamSouls("blue")
	if err != nil {
		s.logger.Error("Failed to get blue souls", zap.Error(err))
	}
	redSouls, err := s.server.festaRepo.GetTeamSouls("red")
	if err != nil {
		s.logger.Error("Failed to get red souls", zap.Error(err))
	}

	bf.WriteUint32(id)
	for _, timestamp := range timestamps {
		bf.WriteUint32(timestamp)
	}
	bf.WriteUint32(uint32(TimeAdjusted().Unix()))
	bf.WriteUint8(4)
	ps.Uint8(bf, "", false)
	bf.WriteUint32(0)
	bf.WriteUint32(blueSouls)
	bf.WriteUint32(redSouls)

	trials, err := s.server.festaRepo.GetTrialsWithMonopoly()
	if err != nil {
		s.logger.Error("Failed to query festa trials", zap.Error(err))
	}
	// em106 (Odibatorasu) is the last monster added in Forward.5; skip trials
	// referencing monsters or items that don't exist in that version.
	if s.server.erupeConfig.RealClientMode <= cfg.F5 {
		filtered := trials[:0]
		for _, t := range trials {
			if (t.Objective == 1 || t.Objective == 2 || t.Objective == 3) && t.GoalID > 106 {
				continue
			}
			if t.Objective == 4 && t.GoalID > 6430 {
				continue
			}
			filtered = append(filtered, t)
		}
		trials = filtered
	}
	bf.WriteUint16(uint16(len(trials)))
	for _, trial := range trials {
		bf.WriteUint32(trial.ID)
		bf.WriteUint16(trial.Objective)
		bf.WriteUint32(trial.GoalID)
		bf.WriteUint16(trial.TimesReq)
		bf.WriteUint16(trial.Locale)
		bf.WriteUint16(trial.Reward)
		bf.WriteInt16(FestivalColorCodes[trial.Monopoly])
		if s.server.erupeConfig.RealClientMode >= cfg.F4 { // Not in S6.0
			bf.WriteUint16(trial.Unk)
		}
	}

	// The Winner and Loser Armor IDs are missing
	// Fields: {Unk0, Unk1, ItemType, Quantity, ItemID, MinHR, MinSR, MinGR}
	rewards := []FestaReward{
		{1, 0, 7, 350, 1520, 0, 0, 0},
		{1, 0, 7, 1000, 7011, 0, 0, 1},
		{1, 0, 12, 1000, 0, 0, 0, 0},
		{1, 0, 13, 0, 0, 0, 0, 0},
		//{1, 0, 1, 0, 0, 0, 0, 0},
		{2, 0, 7, 350, 1520, 0, 0, 0},
		{2, 0, 7, 1000, 7011, 0, 0, 1},
		{2, 0, 12, 1000, 0, 0, 0, 0},
		{2, 0, 13, 0, 0, 0, 0, 0},
		//{2, 0, 4, 0, 0, 0, 0, 0},
		{3, 0, 7, 350, 1520, 0, 0, 0},
		{3, 0, 7, 1000, 7011, 0, 0, 1},
		{3, 0, 12, 1000, 0, 0, 0, 0},
		{3, 0, 13, 0, 0, 0, 0, 0},
		//{3, 0, 1, 0, 0, 0, 0, 0},
		{4, 0, 7, 350, 1520, 0, 0, 0},
		{4, 0, 7, 1000, 7011, 0, 0, 1},
		{4, 0, 12, 1000, 0, 0, 0, 0},
		{4, 0, 13, 0, 0, 0, 0, 0},
		//{4, 0, 4, 0, 0, 0, 0, 0},
		{5, 0, 7, 350, 1520, 0, 0, 0},
		{5, 0, 7, 1000, 7011, 0, 0, 1},
		{5, 0, 12, 1000, 0, 0, 0, 0},
		{5, 0, 13, 0, 0, 0, 0, 0},
		//{5, 0, 1, 0, 0, 0, 0, 0},
	}

	// Item 7011 does not exist before G1 — filter it to prevent client crashes.
	if s.server.erupeConfig.RealClientMode <= cfg.F5 {
		filtered := rewards[:0]
		for _, r := range rewards {
			if r.ItemType == 7 && r.ItemID == 7011 {
				continue
			}
			filtered = append(filtered, r)
		}
		rewards = filtered
	}

	bf.WriteUint16(uint16(len(rewards)))
	for _, reward := range rewards {
		bf.WriteUint8(reward.Unk0)
		bf.WriteUint8(reward.Unk1)
		bf.WriteUint16(reward.ItemType)
		bf.WriteUint16(reward.Quantity)
		bf.WriteUint16(reward.ItemID)
		// Confirmed present in G3 via Wii U disassembly of import_festa_info
		if s.server.erupeConfig.RealClientMode >= cfg.G3 {
			bf.WriteUint16(reward.MinHR)
			bf.WriteUint16(reward.MinSR)
			bf.WriteUint8(reward.MinGR)
		}
	}
	if s.server.erupeConfig.RealClientMode <= cfg.G61 {
		if s.server.erupeConfig.GameplayOptions.MaximumFP > 0xFFFF {
			s.server.erupeConfig.GameplayOptions.MaximumFP = 0xFFFF
		}
		bf.WriteUint16(uint16(s.server.erupeConfig.GameplayOptions.MaximumFP))
	} else {
		bf.WriteUint32(s.server.erupeConfig.GameplayOptions.MaximumFP)
	}
	bf.WriteUint16(100) // Reward multiplier (%)

	bf.WriteUint16(4)
	for i := uint16(0); i < 4; i++ {
		ranking, err := s.server.festaRepo.GetTopGuildForTrial(i + 1)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.logger.Error("Failed to get festa trial ranking", zap.Error(err))
		}
		bf.WriteUint32(ranking.GuildID)
		bf.WriteUint16(i + 1)
		bf.WriteInt16(FestivalColorCodes[ranking.Team])
		ps.Uint8(bf, ranking.GuildName, true)
	}
	bf.WriteUint16(7)
	for i := uint16(0); i < 7; i++ {
		offset := secsPerDay * uint32(i)
		ranking, err := s.server.festaRepo.GetTopGuildInWindow(timestamps[1]+offset, timestamps[1]+offset+secsPerDay)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.logger.Error("Failed to get festa daily ranking", zap.Error(err))
		}
		bf.WriteUint32(ranking.GuildID)
		bf.WriteUint16(i + 1)
		bf.WriteInt16(FestivalColorCodes[ranking.Team])
		ps.Uint8(bf, ranking.GuildName, true)
	}

	bf.WriteUint32(0) // Clan goal
	// Final bonus rates
	bf.WriteUint32(5000) // 5000+ souls
	bf.WriteUint32(2000) // 2000-4999 souls
	bf.WriteUint32(1000) // 1000-1999 souls
	bf.WriteUint32(100)  // 100-999 souls
	bf.WriteUint16(300)  // 300% bonus
	bf.WriteUint16(200)  // 200% bonus
	bf.WriteUint16(150)  // 150% bonus
	bf.WriteUint16(100)  // Normal rate
	bf.WriteUint16(50)   // 50% penalty

	if s.server.erupeConfig.RealClientMode >= cfg.G52 {
		ps.Uint16(bf, "", false)
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func (s *Session) festaPlayer() festaPlayer {
	config := s.server.erupeConfig
	return festaPlayer{charID: s.charID, override: config.DebugOptions.FestaOverride, defaultCourses: config.DefaultCourses, mode: config.RealClientMode}
}

func handleMsgMhfStateFestaU(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfStateFestaU)
	status, err := s.server.festaRepo.Progress(s.festaPlayer())
	if err != nil {
		doAckSimpleFail(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint32(status.personal)
	bf.WriteBool(status.canClaimMain())
	bf.WriteBool(status.claimed)
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfStateFestaG(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfStateFestaG)
	status, err := s.server.festaRepo.Progress(s.festaPlayer())
	resp := byteframe.NewByteFrame()
	if err != nil {
		resp.WriteUint32(0)
		resp.WriteInt32(0)
		resp.WriteInt32(-1)
		resp.WriteInt32(0)
		resp.WriteInt32(0)
	} else {
		resp.WriteUint32(status.total)
		resp.WriteInt32(1)
		resp.WriteInt32(1)
		resp.WriteInt32(1)
		resp.WriteInt32(1)
	}
	doAckBufSucceed(s, pkt.AckHandle, resp.Data())
}

func handleMsgMhfEnumerateFestaMember(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEnumerateFestaMember)
	guild, err := s.server.guildRepo.GetByCharID(s.charID)
	if err != nil || guild == nil {
		doAckSimpleFail(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	members, err := s.server.guildRepo.GetMembers(guild.ID, false)
	if err != nil {
		doAckSimpleFail(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	sort.Slice(members, func(i, j int) bool {
		return members[i].Souls > members[j].Souls
	})
	var validMembers []*GuildMember
	for _, member := range members {
		if member.Souls > 0 {
			validMembers = append(validMembers, member)
		}
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint16(uint16(len(validMembers)))
	bf.WriteUint16(0) // Unk
	for _, member := range validMembers {
		bf.WriteUint32(member.CharID)
		if s.server.erupeConfig.RealClientMode <= cfg.Z1 {
			bf.WriteUint16(uint16(member.Souls))
			bf.WriteUint16(0)
		} else {
			bf.WriteUint32(member.Souls)
		}
	}
	doAckBufSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfVoteFesta(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfVoteFesta)
	if err := s.server.festaRepo.VoteTrial(s.charID, pkt.TrialID); err != nil {
		s.logger.Error("Failed to update festa trial vote", zap.Error(err))
	}
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}

func handleMsgMhfEntryFesta(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEntryFesta)
	status, err := s.server.festaRepo.Progress(s.festaPlayer())
	if err != nil || !status.enrolling || !status.course || !status.officer || status.registered ||
		pkt.FestaID != status.eventID || pkt.GuildID != status.guildID {
		doAckSimpleFail(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	team := uint32(token.RNG.Intn(2))
	teamName := "blue"
	if team == 1 {
		teamName = "red"
	}
	if err := s.server.festaRepo.RegisterGuild(status.guildID, teamName); err != nil {
		doAckSimpleFail(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint32(team)
	doAckSimpleSucceed(s, pkt.AckHandle, bf.Data())
}

func handleMsgMhfChargeFesta(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfChargeFesta)
	status, err := s.server.festaRepo.Progress(s.festaPlayer())
	var total uint32
	for _, n := range pkt.Souls {
		total += uint32(n)
	}
	if err != nil || !status.hunting || !status.course || !status.registered || total > 500 ||
		pkt.FestaID != status.eventID || pkt.GuildID != status.guildID ||
		s.server.festaService.SubmitSouls(s.charID, status.guildID, pkt.Souls) != nil {
		doAckSimpleFail(s, pkt.AckHandle, make([]byte, 4))
		return
	}
	doAckSimpleSucceed(s, pkt.AckHandle, make([]byte, 4))
}

func handleMsgMhfAcquireFesta(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfAcquireFesta)
	claimFesta(s, pkt.AckHandle, festaClaim{kind: "main", eventID: pkt.FestaID, guildID: pkt.GuildID})
}

func handleMsgMhfAcquireFestaPersonalPrize(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfAcquireFestaPersonalPrize)
	claimFesta(s, pkt.AckHandle, festaClaim{kind: "personal", prizeID: pkt.PrizeID})
}

func handleMsgMhfAcquireFestaIntermediatePrize(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfAcquireFestaIntermediatePrize)
	claimFesta(s, pkt.AckHandle, festaClaim{kind: "guild", prizeID: pkt.PrizeID})
}

func claimFesta(s *Session, ack uint32, claim festaClaim) {
	if err := s.server.festaRepo.ClaimPrize(s.festaPlayer(), claim); err != nil {
		doAckSimpleFail(s, ack, make([]byte, 4))
		return
	}
	doAckSimpleSucceed(s, ack, make([]byte, 4))
}

// Prize represents a festa prize entry.
type Prize struct {
	ID       uint32 `db:"id"`
	Tier     uint32 `db:"tier"`
	SoulsReq uint32 `db:"souls_req"`
	ItemID   uint32 `db:"item_id"`
	NumItem  uint32 `db:"num_item"`
	Claimed  int    `db:"claimed"`
}

func writePrizeList(s *Session, pkt mhfpacket.MHFPacket, ackHandle uint32, prizeType string) {
	prizes, err := s.server.festaRepo.ListPrizes(s.charID, prizeType)
	var count uint32
	prizeData := byteframe.NewByteFrame()
	if err != nil {
		s.logger.Error("Failed to query festa prizes", zap.Error(err), zap.String("type", prizeType))
	} else {
		for _, prize := range prizes {
			count++
			prizeData.WriteUint32(prize.ID)
			prizeData.WriteUint32(prize.Tier)
			prizeData.WriteUint32(prize.SoulsReq)
			prizeData.WriteUint32(7) // Unk
			prizeData.WriteUint32(prize.ItemID)
			prizeData.WriteUint32(prize.NumItem)
			prizeData.WriteBool(prize.Claimed > 0)
		}
	}
	bf := byteframe.NewByteFrame()
	bf.WriteUint32(count)
	bf.WriteBytes(prizeData.Data())
	doAckBufSucceed(s, ackHandle, bf.Data())
}

func handleMsgMhfEnumerateFestaPersonalPrize(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEnumerateFestaPersonalPrize)
	writePrizeList(s, p, pkt.AckHandle, "personal")
}

func handleMsgMhfEnumerateFestaIntermediatePrize(s *Session, p mhfpacket.MHFPacket) {
	pkt := p.(*mhfpacket.MsgMhfEnumerateFestaIntermediatePrize)
	writePrizeList(s, p, pkt.AckHandle, "guild")
}
