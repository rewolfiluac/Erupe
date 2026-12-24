package channelserver

import (
	"database/sql"
	"errors"
	"math/rand"
	"slices"
	"time"

	"erupe-ce/common/byteframe"
)

// GachaService encapsulates business logic for the gacha lottery system.
type GachaService struct {
	gachaRepo GachaRepo
}

func NewGachaService(gr GachaRepo) *GachaService {
	return &GachaService{gachaRepo: gr}
}

// GachaReward represents a single gacha reward item with rarity.
type GachaReward struct {
	ItemType uint8
	ItemID   uint16
	Quantity uint16
	Rarity   uint8
}

// GachaPlayResult holds the outcome of a normal or box gacha play.
type GachaPlayResult struct {
	Rewards []GachaReward
}

// StepupPlayResult holds the outcome of a stepup gacha play.
type StepupPlayResult struct {
	RandomRewards     []GachaReward
	GuaranteedRewards []GachaReward
}

// StepupStatus holds the current stepup state for a character on a gacha.
type StepupStatus struct {
	Step uint8
}

const (
	gachaNormal = 0
	gachaStepup = 1
	gachaBox    = 4
)

type gachaPlay struct {
	userID, charID, gachaID uint32
	rollType, kind          uint8
}

type drawGacha func(repo gachaDrawRepo, rolls int, pending []byte, now time.Time) ([]byte, error)

func (svc *GachaService) PlayNormalGacha(userID, charID, gachaID uint32, rollType uint8) (*GachaPlayResult, error) {
	return svc.play(gachaPlay{userID, charID, gachaID, rollType, gachaNormal})
}

func (svc *GachaService) PlayBoxGacha(userID, charID, gachaID uint32, rollType uint8) (*GachaPlayResult, error) {
	return svc.play(gachaPlay{userID, charID, gachaID, rollType, gachaBox})
}

func (svc *GachaService) play(req gachaPlay) (*GachaPlayResult, error) {
	result, err := svc.draw(req)
	if err != nil {
		return nil, err
	}
	return &GachaPlayResult{Rewards: result.RandomRewards}, nil
}

func (svc *GachaService) PlayStepupGacha(userID, charID, gachaID uint32, rollType uint8) (*StepupPlayResult, error) {
	return svc.draw(gachaPlay{userID, charID, gachaID, rollType, gachaStepup})
}

func (svc *GachaService) draw(req gachaPlay) (*StepupPlayResult, error) {
	var result StepupPlayResult
	err := svc.gachaRepo.Draw(req, func(q gachaDrawRepo, rolls int, pending []byte, now time.Time) ([]byte, error) {
		if req.kind == gachaStepup {
			step, err := currentGachaStep(q, req.gachaID, req.charID, now)
			if err != nil {
				return nil, err
			}
			if step != req.rollType {
				return nil, errors.New("unexpected gacha step")
			}
			guaranteed, err := q.GetGuaranteedItems(req.rollType, req.gachaID)
			if err != nil {
				return nil, err
			}
			result.GuaranteedRewards = gachaRewards(guaranteed, 0)
			if err := q.DeleteStepup(req.gachaID, req.charID); err != nil {
				return nil, err
			}
			if err := q.InsertStepup(req.gachaID, req.rollType+1, req.charID); err != nil {
				return nil, err
			}
		}
		if rolls > 0 {
			random, err := req.roll(q, rolls)
			if err != nil {
				return nil, err
			}
			result.RandomRewards = random
		}
		return result.prependTo(pending)
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func (req gachaPlay) roll(q gachaDrawRepo, rolls int) ([]GachaReward, error) {
	entries, err := q.GetRewardPool(req.gachaID)
	if err != nil {
		return nil, err
	}
	box := req.kind == gachaBox
	if box {
		drawn, err := q.GetBoxEntryIDs(req.gachaID, req.charID)
		if err != nil {
			return nil, err
		}
		entries = slices.DeleteFunc(entries, func(e GachaEntry) bool { return slices.Contains(drawn, e.ID) })
	}
	selected, err := getRandomEntries(entries, rolls, box)
	if err != nil {
		return nil, err
	}
	var rewards []GachaReward
	for _, entry := range selected {
		items, err := q.GetItemsForEntry(entry.ID)
		if err != nil {
			return nil, err
		}
		if len(items) == 0 {
			return nil, errors.New("empty gacha prize")
		}
		if box {
			if err := q.InsertBoxEntry(req.gachaID, entry.ID, req.charID); err != nil {
				return nil, err
			}
			entry.Rarity = 0
		}
		rewards = append(rewards, gachaRewards(items, entry.Rarity)...)
	}
	return rewards, nil
}

func gachaRewards(items []GachaItem, rarity uint8) []GachaReward {
	rewards := make([]GachaReward, len(items))
	for i, item := range items {
		rewards[i] = GachaReward{ItemType: item.ItemType, ItemID: item.ItemID, Quantity: item.Quantity, Rarity: rarity}
	}
	return rewards
}

const gachaItemSize = 5

func validGachaQueue(queue []byte) bool {
	return len(queue) == 0 || len(queue) == 1+int(queue[0])*gachaItemSize
}

func (r StepupPlayResult) prependTo(pending []byte) ([]byte, error) {
	count := len(r.GuaranteedRewards) + len(r.RandomRewards)
	if count == 0 {
		return nil, errors.New("empty gacha draw")
	}
	if len(pending) > 0 {
		if !validGachaQueue(pending) {
			return nil, errors.New("invalid gacha item queue")
		}
		count += int(pending[0])
		pending = pending[1:]
	}
	if count > 255 {
		return nil, errors.New("gacha item queue is full")
	}
	buf := byteframe.NewByteFrame()
	buf.WriteUint8(uint8(count))
	for _, rewards := range [][]GachaReward{r.GuaranteedRewards, r.RandomRewards} {
		for _, r := range rewards {
			buf.WriteUint8(r.ItemType)
			buf.WriteUint16(r.ItemID)
			buf.WriteUint16(r.Quantity)
		}
	}
	buf.WriteBytes(pending)
	return buf.Data(), nil
}

func gachaDayStart(now time.Time) time.Time {
	y, m, d := now.Date()
	midday := time.Date(y, m, d, 12, 0, 0, 0, now.Location())
	if now.Before(midday) {
		return midday.Add(-24 * time.Hour)
	}
	return midday
}

func currentGachaStep(q gachaDrawRepo, gachaID, charID uint32, now time.Time) (uint8, error) {
	step, created, err := q.GetStepupWithTime(gachaID, charID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !created.Before(gachaDayStart(now)) {
		exists, err := q.HasEntryType(gachaID, step)
		if err != nil {
			return 0, err
		}
		if exists {
			return step, nil
		}
	}
	return 0, nil
}

func (svc *GachaService) GetStepupStatus(gachaID, charID uint32, now time.Time) (*StepupStatus, error) {
	step, err := currentGachaStep(svc.gachaRepo, gachaID, charID, now)
	return &StepupStatus{Step: step}, err
}

// GetBoxInfo returns the entry IDs already drawn for a box gacha.
func (svc *GachaService) GetBoxInfo(gachaID, charID uint32) ([]uint32, error) {
	return svc.gachaRepo.GetBoxEntryIDs(gachaID, charID)
}

// ResetBox clears all drawn entries for a box gacha.
func (svc *GachaService) ResetBox(gachaID, charID uint32) error {
	return svc.gachaRepo.DeleteBoxEntries(gachaID, charID)
}

// getRandomEntries selects random gacha entries. In non-box mode, entries are
// chosen with weighted probability (with replacement). In box mode, entries are
// chosen uniformly without replacement.
func getRandomEntries(entries []GachaEntry, rolls int, isBox bool) ([]GachaEntry, error) {
	if len(entries) == 0 {
		return nil, errors.New("no gacha entries available")
	}
	if isBox && rolls > len(entries) {
		return nil, errors.New("not enough prizes remaining in box")
	}
	var chosen []GachaEntry
	var totalWeight float64
	for i := range entries {
		totalWeight += entries[i].Weight
	}
	if !isBox && totalWeight <= 0 {
		return nil, errors.New("gacha entries have zero total weight")
	}
	for rolls != len(chosen) {
		if !isBox {
			result := rand.Float64() * totalWeight
			for _, entry := range entries {
				result -= entry.Weight
				if result < 0 {
					chosen = append(chosen, entry)
					break
				}
			}
		} else {
			result := rand.Intn(len(entries))
			chosen = append(chosen, entries[result])
			entries[result] = entries[len(entries)-1]
			entries = entries[:len(entries)-1]
		}
	}
	return chosen, nil
}
