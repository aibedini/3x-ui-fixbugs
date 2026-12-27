package database

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func TestHubLinkClientIsPrunedWithItsMembership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x-ui.db")
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDB() })
	record := &model.ClientRecord{Email: "a"}
	if err := GetDB().Create(record).Error; err != nil {
		t.Fatal(err)
	}
	for _, inbound := range []int{1, 2} {
		if err := GetDB().Create(&model.Inbound{Id: inbound, Port: 4000 + inbound, Tag: fmt.Sprintf("in-%d", inbound)}).Error; err != nil {
			t.Fatal(err)
		}
		if err := GetDB().Create(&model.ClientInbound{ClientId: record.Id, InboundId: inbound}).Error; err != nil {
			t.Fatal(err)
		}
		if err := GetDB().Create(&model.HubLinkClient{LinkId: 1, InboundId: inbound, ClientId: record.Id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	// A claim without a membership is one a start must clear.
	if err := GetDB().Create(&model.HubLinkClient{LinkId: 1, InboundId: 3, ClientId: record.Id}).Error; err != nil {
		t.Fatal(err)
	}
	// A second start must keep the trigger working.
	if err := CloseDB(); err != nil {
		t.Fatal(err)
	}
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	if err := GetDB().Where("inbound_id = ?", 1).Delete(&model.ClientInbound{}).Error; err != nil {
		t.Fatal(err)
	}
	var left []int
	if err := GetDB().Model(&model.HubLinkClient{}).Pluck("inbound_id", &left).Error; err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0] != 2 {
		t.Fatalf("claims left on inbounds %v, want only 2", left)
	}
}
