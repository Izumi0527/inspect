package settings

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"github.com/your-org/inspect-system/backend-go/internal/devices"
)

func (s *Service) exportDevicesSnapshot(ctx context.Context) (*DevicesBackupSnapshot, error) {
	if !s.isReady() {
		return nil, fmt.Errorf("database not initialized")
	}
	var groups []devices.DeviceGroup
	if err := s.db.WithContext(ctx).Order("id asc").Find(&groups).Error; err != nil {
		return nil, err
	}
	idToName, groupItems := buildExportedGroupItems(groups)

	var devList []devices.Device
	if err := s.db.WithContext(ctx).Order("ip_address asc, id asc").Find(&devList).Error; err != nil {
		return nil, err
	}
	deviceItems, err := buildExportedDeviceItems(devList, idToName)
	if err != nil {
		return nil, err
	}
	return &DevicesBackupSnapshot{Groups: groupItems, Devices: deviceItems}, nil
}

func buildExportedGroupItems(groups []devices.DeviceGroup) (map[int]string, []DeviceGroupBackupItem) {
	idToName := make(map[int]string, len(groups))
	for _, g := range groups {
		idToName[g.ID] = g.Name
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Name == groups[j].Name {
			return groups[i].ID < groups[j].ID
		}
		return groups[i].Name < groups[j].Name
	})
	raw := make([]DeviceGroupBackupItem, 0, len(groups))
	for _, g := range groups {
		raw = append(raw, DeviceGroupBackupItem{
			Name:        g.Name,
			ParentName:  lookupNamePtr(g.ParentID, idToName),
			Description: g.Description,
			IsActive:    g.IsActive,
		})
	}
	return idToName, orderBackupGroupItemsTopologically(raw)
}

func buildExportedDeviceItems(devList []devices.Device, idToName map[int]string) ([]DeviceBackupItem, error) {
	items := make([]DeviceBackupItem, 0, len(devList))
	for _, dev := range devList {
		// GORM AfterFind 已将内存凭据解密为明文，落盘前必须转回 enc:v1:... 密文。
		encrypted, err := devices.EncryptDeviceForBackup(dev)
		if err != nil {
			return nil, err
		}
		items = append(items, DeviceBackupItem{GroupName: lookupNamePtr(dev.GroupID, idToName), Device: encrypted})
	}
	return items, nil
}

func lookupNamePtr(idPtr *int, idToName map[int]string) *string {
	if idPtr == nil {
		return nil
	}
	if name, ok := idToName[*idPtr]; ok {
		return &name
	}
	return nil
}

func resolveIDPtr(namePtr *string, nameToID map[string]int) *int {
	if namePtr == nil || strings.TrimSpace(*namePtr) == "" {
		return nil
	}
	if id, ok := nameToID[strings.TrimSpace(*namePtr)]; ok {
		return &id
	}
	return nil
}

func orderBackupGroupItemsTopologically(items []DeviceGroupBackupItem) []DeviceGroupBackupItem {
	byName := make(map[string]DeviceGroupBackupItem, len(items))
	for _, item := range items {
		if name := strings.TrimSpace(item.Name); name != "" {
			byName[name] = item
		}
	}
	visited, visiting := make(map[string]bool, len(byName)), make(map[string]bool, len(byName))
	ordered := make([]DeviceGroupBackupItem, 0, len(items))
	var visit func(string)
	visit = func(name string) {
		if visited[name] || visiting[name] {
			return
		}
		item, ok := byName[name]
		if !ok {
			return
		}
		visiting[name] = true
		if item.ParentName != nil {
			if p := strings.TrimSpace(*item.ParentName); p != "" && p != name {
				visit(p)
			}
		}
		visiting[name] = false
		visited[name] = true
		ordered = append(ordered, item)
	}
	for _, item := range items {
		if name := strings.TrimSpace(item.Name); name != "" {
			visit(name)
		}
	}
	return ordered
}

func (s *Service) restoreDevicesSnapshot(ctx context.Context, snap *DevicesBackupSnapshot) (createdDevices, updatedDevices, restoredGroups, credSkipped int, ipToNewID map[string]int, err error) {
	ipToNewID = make(map[string]int)
	if !s.isReady() {
		return 0, 0, 0, 0, ipToNewID, fmt.Errorf("database not initialized")
	}
	if snap == nil {
		return 0, 0, 0, 0, ipToNewID, nil
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		nameToID, groupsCount, groupErr := restoreDeviceGroupTree(tx, snap.Groups)
		if groupErr != nil {
			return groupErr
		}
		restoredGroups = groupsCount
		created, updated, skipped, idMap, devErr := restoreDeviceRecords(tx, snap.Devices, nameToID)
		if devErr != nil {
			return devErr
		}
		createdDevices, updatedDevices, credSkipped, ipToNewID = created, updated, skipped, idMap
		return nil
	})
	return createdDevices, updatedDevices, restoredGroups, credSkipped, ipToNewID, err
}

func restoreDeviceGroupTree(tx *gorm.DB, items []DeviceGroupBackupItem) (map[string]int, int, error) {
	var existingRows []devices.DeviceGroup
	if err := tx.Find(&existingRows).Error; err != nil {
		return nil, 0, err
	}
	existingByName := make(map[string]devices.DeviceGroup, len(existingRows))
	nameToID := make(map[string]int, len(existingRows)+len(items))
	for _, row := range existingRows {
		existingByName[row.Name] = row
		nameToID[row.Name] = row.ID
	}

	restoredCount, now := 0, time.Now().UTC()
	for _, item := range orderBackupGroupItemsTopologically(items) {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			continue
		}
		saved, err := upsertRestoredGroup(tx, item, name, nameToID, existingByName, now)
		if err != nil {
			return nil, restoredCount, err
		}
		nameToID[name], existingByName[name] = saved.ID, saved
		restoredCount++
	}
	return nameToID, restoredCount, nil
}

func upsertRestoredGroup(tx *gorm.DB, item DeviceGroupBackupItem, name string, nameToID map[string]int, existingByName map[string]devices.DeviceGroup, now time.Time) (devices.DeviceGroup, error) {
	parentID := resolveIDPtr(item.ParentName, nameToID)
	if ex, exists := existingByName[name]; exists {
		ex.Description, ex.ParentID, ex.UpdatedAt = item.Description, parentID, &now
		if item.IsActive != nil {
			ex.IsActive = item.IsActive
		}
		return ex, tx.Save(&ex).Error
	}
	active := true
	isActive := item.IsActive
	if isActive == nil {
		isActive = &active
	}
	created := devices.DeviceGroup{
		Name: name, Description: item.Description, ParentID: parentID,
		IsActive: isActive, CreatedAt: &now, UpdatedAt: &now,
	}
	return created, tx.Create(&created).Error
}

func restoreDeviceRecords(tx *gorm.DB, items []DeviceBackupItem, groupNameToID map[string]int) (createdCount, updatedCount, credSkipped int, ipToNewID map[string]int, err error) {
	ipToNewID = make(map[string]int, len(items))
	now := time.Now().UTC()
	for _, item := range items {
		ip := strings.TrimSpace(item.Device.IPAddress)
		if ip == "" {
			continue
		}
		isCreated, skipped, newID, upErr := upsertRestoredDevice(tx, item, ip, groupNameToID, now)
		if upErr != nil {
			return createdCount, updatedCount, credSkipped, ipToNewID, upErr
		}
		if skipped {
			credSkipped++
		}
		if isCreated {
			createdCount++
		} else {
			updatedCount++
		}
		ipToNewID[ip] = newID
	}
	return createdCount, updatedCount, credSkipped, ipToNewID, nil
}

func upsertRestoredDevice(tx *gorm.DB, item DeviceBackupItem, ip string, groupNameToID map[string]int, now time.Time) (bool, bool, int, error) {
	var existing devices.Device
	lookupErr := tx.Where("ip_address = ?", ip).Take(&existing).Error
	if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
		return false, false, 0, lookupErr
	}
	exists := lookupErr == nil
	var existingPtr *devices.Device
	if exists {
		existingPtr = &existing
	}

	incoming, credSkipped, err := prepareIncomingDevice(item, ip, groupNameToID, existingPtr, now)
	if err != nil {
		return false, credSkipped, 0, err
	}
	if exists {
		incoming.ID = existing.ID
		if incoming.CreatedAt == nil {
			incoming.CreatedAt = existing.CreatedAt
		}
		return false, credSkipped, incoming.ID, tx.Save(&incoming).Error
	}
	incoming.ID = 0
	if incoming.CreatedAt == nil {
		incoming.CreatedAt = &now
	}
	if err := tx.Create(&incoming).Error; err != nil {
		return false, credSkipped, 0, err
	}
	return true, credSkipped, incoming.ID, nil
}

func prepareIncomingDevice(item DeviceBackupItem, ip string, groupNameToID map[string]int, existing *devices.Device, now time.Time) (devices.Device, bool, error) {
	incoming := item.Device
	incoming.IPAddress = ip
	incoming.GroupID = resolveIDPtr(item.GroupName, groupNameToID)
	if normalized, ok := devices.NormalizeTopologyRoleValue(incoming.TopologyRole); ok {
		incoming.TopologyRole = normalized
	} else {
		incoming.TopologyRole = devices.TopologyRoleAccess
		incoming.TopologyRoleManual = false
	}
	if strings.TrimSpace(incoming.Status) == "" {
		incoming.Status = "unknown"
	}
	if len(incoming.Tags) == 0 {
		incoming.Tags = datatypes.JSON([]byte("{}"))
	}
	incoming.UpdatedAt = &now
	credSkipped, err := devices.PrepareDeviceCredentialsForRestore(&incoming, existing)
	return incoming, credSkipped, err
}
