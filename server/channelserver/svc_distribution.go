package channelserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"erupe-ce/common/mhfcourse"
	"erupe-ce/common/mhfitem"
	cfg "erupe-ce/config"
)

type DistributionClaim struct {
	UserID, CharID, DistributionID uint32
	DistributionType               uint8
}

type distributionOffer struct {
	distribution Distribution
	items        []DistributionItem
	hr, gr       uint16
	rights       uint32
}

type distributionGrant struct {
	config    *cfg.Config
	items     []mhfitem.MHFItemStack
	equipment []mhfitem.MHFEquipment
	netcafe   int64
	premium   int64
	trial     int64
	frontier  int64
	rp        int64
}

type DistributionService struct {
	repo   DistributionRepo
	config *cfg.Config
}

func NewDistributionService(repo DistributionRepo, config *cfg.Config) *DistributionService {
	return &DistributionService{repo: repo, config: config}
}

func (svc *DistributionService) Claim(req DistributionClaim) error {
	if req.DistributionID == 0 || req.CharID == 0 || req.UserID == 0 {
		return errDistributionNotClaimable
	}
	return svc.repo.Claim(req, svc.prepareGrant)
}

func (svc *DistributionService) prepareGrant(offer distributionOffer) (distributionGrant, error) {
	dist := offer.distribution
	if dist.TimesAccepted >= dist.TimesAcceptable {
		return distributionGrant{}, fmt.Errorf("%w: already accepted", errDistributionNotClaimable)
	}
	if dist.Deadline.After(time.Unix(0, 0)) && !dist.Deadline.After(time.Now()) {
		return distributionGrant{}, fmt.Errorf("%w: deadline passed", errDistributionNotClaimable)
	}
	if len(offer.items) == 0 || len(offer.items) > math.MaxUint16 {
		return distributionGrant{}, fmt.Errorf("%w: invalid item count", errDistributionNotClaimable)
	}
	if err := distributionRankAllowed(dist, offer.hr, offer.gr); err != nil {
		return distributionGrant{}, fmt.Errorf("%w: %v", errDistributionNotClaimable, err)
	}
	if dist.Rights != 0 {
		_, rights := mhfcourse.GetCourseStruct(offer.rights, svc.config.DefaultCourses)
		if rights&dist.Rights != dist.Rights {
			return distributionGrant{}, fmt.Errorf("%w: missing required course", errDistributionNotClaimable)
		}
	}

	grant := distributionGrant{config: svc.config}
	for _, item := range offer.items {
		switch item.ItemType {
		case 0, 1, 2, 3, 4, 5, 6, 7:
			if item.ItemID == 0 || item.ItemID > math.MaxUint16 || item.Quantity == 0 || item.Quantity > math.MaxUint16 {
				return distributionGrant{}, fmt.Errorf("invalid reward type=%d id=%d quantity=%d", item.ItemType, item.ItemID, item.Quantity)
			}
			if item.ItemType == 7 {
				grant.items = append(grant.items, mhfitem.MHFItemStack{
					Item:     mhfitem.MHFItem{ItemID: uint16(item.ItemID)},
					Quantity: uint16(item.Quantity),
				})
				continue
			}
			if len(grant.equipment)+int(item.Quantity) > math.MaxUint16 {
				return distributionGrant{}, errors.New("too many reward equipment pieces")
			}
			for range item.Quantity {
				grant.equipment = append(grant.equipment, newDistributionEquipment(item.ItemType, uint16(item.ItemID)))
			}
		case 17:
			grant.netcafe += int64(item.Quantity)
		case 19:
			grant.premium += int64(item.Quantity)
		case 20:
			grant.trial += int64(item.Quantity)
		case 21:
			grant.frontier += int64(item.Quantity)
		case 23:
			grant.rp += int64(item.Quantity)
		case 30, 31:
			// The client unlocks the extra box pages from the successful ACK.
		default:
			return distributionGrant{}, fmt.Errorf("unsupported distribution item type: %d", item.ItemType)
		}
	}
	return grant, nil
}

func distributionRankAllowed(dist Distribution, hr, gr uint16) error {
	if dist.MinHR >= 0 && hr < uint16(dist.MinHR) {
		return fmt.Errorf("HR %d below minimum %d", hr, dist.MinHR)
	}
	if dist.MaxHR >= 0 && hr > uint16(dist.MaxHR) {
		return fmt.Errorf("HR %d above maximum %d", hr, dist.MaxHR)
	}
	if dist.MinGR >= 0 && gr < uint16(dist.MinGR) {
		return fmt.Errorf("GR %d below minimum %d", gr, dist.MinGR)
	}
	if dist.MaxGR >= 0 && gr > uint16(dist.MaxGR) {
		return fmt.Errorf("GR %d above maximum %d", gr, dist.MaxGR)
	}
	if dist.MinSR >= 0 || dist.MaxSR >= 0 {
		return fmt.Errorf("SR-gated distributions are not supported")
	}
	return nil
}

func (g distributionGrant) addGifts(box *warehouseBox) error {
	if len(g.items) > 0 {
		if err := box.addItems(g.items); err != nil {
			return err
		}
	}
	if len(g.equipment) == 0 {
		return nil
	}
	mode := g.config.RealClientMode
	existing, err := decodeEquipment(box.equipment, mode)
	if err != nil {
		return err
	}
	if len(existing)+len(g.equipment) > math.MaxUint16 {
		return errors.New("equipment gift box is full")
	}
	ids := make(warehouseIDs, len(existing)+len(g.equipment))
	for _, equipment := range existing {
		ids[equipment.WarehouseID] = true
	}
	for i := range g.equipment {
		g.equipment[i].WarehouseID = ids.next()
	}
	box.equipment = mhfitem.SerializeWarehouseEquipment(append(existing, g.equipment...), mode)
	return nil
}

func newDistributionEquipment(itemType uint8, itemID uint16) mhfitem.MHFEquipment {
	equipment := mhfitem.MHFEquipment{
		ItemType:    itemType,
		ItemID:      itemID,
		Level:       1,
		Decorations: make([]mhfitem.MHFItem, 3),
		Sigils:      make([]mhfitem.MHFSigil, 3),
	}
	for i := range equipment.Sigils {
		equipment.Sigils[i].Effects = make([]mhfitem.MHFSigilEffect, 3)
	}
	return equipment
}

func (g distributionGrant) addRP(data, storedHash []byte) ([]byte, []byte, error) {
	mode := g.config.RealClientMode
	offset, ok := getPointers(mode)[pRP]
	if !ok || mode < cfg.F4 {
		return nil, nil, errors.New("RP is unsupported for this client")
	}
	save := CharacterSaveData{compSave: data}
	if err := save.Decompress(); err != nil {
		return nil, nil, err
	}
	if len(save.decompSave) < offset+saveFieldRP {
		return nil, nil, errors.New("missing RP field in character save")
	}
	if storedHash != nil && !g.config.DisableSaveIntegrityCheck {
		current := sha256.Sum256(save.decompSave)
		if !bytes.Equal(current[:], storedHash) {
			return nil, nil, errors.New("character save checksum mismatch")
		}
	}
	field := save.decompSave[offset : offset+saveFieldRP]
	total := int64(binary.LittleEndian.Uint16(field)) + g.rp
	if total > math.MaxUint16 {
		return nil, nil, errors.New("RP limit exceeded")
	}
	binary.LittleEndian.PutUint16(field, uint16(total))
	hash := sha256.Sum256(save.decompSave)
	if mode < cfg.G1 {
		return save.decompSave, hash[:], nil
	}
	if err := save.Compress(); err != nil {
		return nil, nil, err
	}
	return save.compSave, hash[:], nil
}
