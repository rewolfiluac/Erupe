package channelserver

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"testing"

	"erupe-ce/common/mhfitem"
	cfg "erupe-ce/config"
)

func TestDistributionFullGiftBoxCanRetry(t *testing.T) {
	items := make([]mhfitem.MHFItemStack, math.MaxUint16)
	for i := range items {
		items[i] = mhfitem.MHFItemStack{WarehouseID: uint32(i + 1), Item: mhfitem.MHFItem{ItemID: 1}, Quantity: 1}
	}
	full := mhfitem.SerializeWarehouseItems(items)
	repo := &mockDistRepo{
		items: map[uint32][]DistributionItem{1: {{ItemType: 7, ItemID: 2, Quantity: 3}}},
		box:   warehouseBox{items: bytes.Clone(full)},
	}
	service := NewDistributionService(repo, &cfg.Config{RealClientMode: cfg.ZZ})
	req := DistributionClaim{DistributionID: 1, UserID: 1, CharID: 2}
	if err := service.Claim(req); err == nil || !bytes.Equal(repo.box.items, full) || repo.recordedDist != 0 {
		t.Fatal("full gift box must reject the entire claim without consuming it")
	}

	repo.box.items = mhfitem.SerializeWarehouseItems(items[:len(items)-1])
	if err := service.Claim(req); err != nil {
		t.Fatal(err)
	}
	got, err := decodeWarehouse(repo.box.items, mhfitem.ReadWarehouseItem)
	if err != nil || len(got) != len(items) || repo.recordedDist != req.DistributionID {
		t.Fatalf("retry after freeing a slot yielded %d stacks, err=%v", len(got), err)
	}
	last := got[len(got)-1]
	if last.Item.ItemID != 2 || last.Quantity != 3 || last.WarehouseID < math.MaxUint16 {
		t.Errorf("unexpected final stack or duplicate warehouse ID: %+v", last)
	}
}

func TestDistributionRPUpdatesOnlyRPAndChecksum(t *testing.T) {
	mode := cfg.ZZ
	offset := getPointers(mode)[pRP]
	raw := make([]byte, 150000)
	raw[123] = 7
	binary.LittleEndian.PutUint16(raw[offset:], math.MaxUint16-5)
	hash := sha256.Sum256(raw)
	save := CharacterSaveData{decompSave: raw}
	if err := save.Compress(); err != nil {
		t.Fatal(err)
	}
	grant := distributionGrant{config: &cfg.Config{RealClientMode: mode}, rp: 5}
	if _, _, err := grant.addRP(save.compSave, []byte("invalid")); err == nil {
		t.Fatal("accepted damaged save")
	}
	encoded, stored, err := grant.addRP(save.compSave, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	got := CharacterSaveData{compSave: encoded}
	if err := got.Decompress(); err != nil {
		t.Fatal(err)
	}
	binary.LittleEndian.PutUint16(raw[offset:], math.MaxUint16)
	wantHash := sha256.Sum256(raw)
	if !bytes.Equal(got.decompSave, raw) || !bytes.Equal(stored, wantHash[:]) {
		t.Fatal("savedata or checksum did not match RP-only change")
	}
	if _, _, err := grant.addRP(encoded, stored); err == nil {
		t.Fatal("RP overflow was not rejected")
	}
}
