package channelserver

import (
	"errors"
	"math"

	"erupe-ce/common/byteframe"
	"erupe-ce/common/mhfitem"
	"erupe-ce/common/token"
	cfg "erupe-ce/config"
)

const giftBoxIndex = 10

type warehouseBox struct {
	items, equipment []byte
}

type warehouseIDs map[uint32]bool

func (ids warehouseIDs) next() uint32 {
	for {
		id := token.RNG.Uint32()
		if id != 0 && !ids[id] {
			ids[id] = true
			return id
		}
	}
}

func decodeWarehouse[T any](data []byte, read func(*byteframe.ByteFrame) T) ([]T, error) {
	if len(data) == 0 {
		return nil, nil
	}
	frame := byteframe.NewByteFrameFromBytes(data)
	count := frame.ReadUint16()
	frame.ReadUint16()
	var records []T
	for range count {
		record := read(frame)
		if err := frame.Err(); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	if frame.Err() != nil || len(frame.DataFromCurrent()) != 0 {
		return nil, errors.New("invalid warehouse record count")
	}
	return records, nil
}

func decodeEquipment(data []byte, mode cfg.Mode) ([]mhfitem.MHFEquipment, error) {
	return decodeWarehouse(data, func(frame *byteframe.ByteFrame) mhfitem.MHFEquipment {
		return mhfitem.ReadWarehouseEquipment(frame, mode)
	})
}

func (box *warehouseBox) addItems(items []mhfitem.MHFItemStack) error {
	existing, err := decodeWarehouse(box.items, mhfitem.ReadWarehouseItem)
	if err != nil {
		return err
	}
	if len(existing)+len(items) > math.MaxUint16 {
		return errors.New("item gift box is full")
	}
	ids := make(warehouseIDs, len(existing)+len(items))
	for _, item := range existing {
		ids[item.WarehouseID] = true
	}
	for i := range items {
		items[i].WarehouseID = ids.next()
	}
	box.items = mhfitem.SerializeWarehouseItems(append(existing, items...))
	return nil
}

func (box *warehouseBox) updateItems(changes []mhfitem.MHFItemStack) error {
	old, err := decodeWarehouse(box.items, mhfitem.ReadWarehouseItem)
	if err != nil {
		return err
	}
	merged := mhfitem.DiffItemStacks(old, changes)
	if len(merged) > math.MaxUint16 {
		return errors.New("too many warehouse items")
	}
	box.items = mhfitem.SerializeWarehouseItems(merged)
	return nil
}

func (box *warehouseBox) updateEquipment(changes []mhfitem.MHFEquipment, mode cfg.Mode) error {
	old, err := decodeEquipment(box.equipment, mode)
	if err != nil {
		return err
	}
	var merged []mhfitem.MHFEquipment
	for _, updated := range changes {
		exists := false
		for i := range old {
			if old[i].WarehouseID == updated.WarehouseID {
				exists = true
				old[i].ItemID = updated.ItemID
				break
			}
		}
		if !exists {
			updated.WarehouseID = token.RNG.Uint32()
			merged = append(merged, updated)
		}
	}
	for _, equip := range old {
		if equip.ItemID > 0 {
			merged = append(merged, equip)
		}
	}
	if len(merged) > math.MaxUint16 {
		return errors.New("too many warehouse equipment pieces")
	}
	box.equipment = mhfitem.SerializeWarehouseEquipment(merged, mode)
	return nil
}
