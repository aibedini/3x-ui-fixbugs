package database

import (
	"path/filepath"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
)

func openPanelDB(t *testing.T) {
	t.Helper()
	if err := InitDB(filepath.Join(t.TempDir(), "x-ui.db")); err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { _ = CloseDB() })
}

func mustCreate(t *testing.T, rows ...any) {
	t.Helper()
	for _, row := range rows {
		if err := db.Create(row).Error; err != nil {
			t.Fatalf("create %T: %v", row, err)
		}
	}
}

func TestNodePanelClaimIsPrunedWithItsMembership(t *testing.T) {
	openPanelDB(t)
	mustCreate(t,
		&model.Inbound{Id: 1, Tag: "one", Port: 1001, Protocol: model.VLESS},
		&model.Inbound{Id: 2, Tag: "two", Port: 1002, Protocol: model.VLESS},
		&model.ClientRecord{Id: 7, Email: "seven"},
		&model.ClientInbound{ClientId: 7, InboundId: 1},
		&model.ClientInbound{ClientId: 7, InboundId: 2},
		&model.NodePanelClient{PanelId: 1, InboundId: 1, ClientId: 7},
		&model.NodePanelClient{PanelId: 1, InboundId: 2, ClientId: 7},
	)
	if err := db.Where("client_id = ? AND inbound_id = ?", 7, 1).Delete(&model.ClientInbound{}).Error; err != nil {
		t.Fatalf("detach: %v", err)
	}
	var left []model.NodePanelClient
	if err := db.Find(&left).Error; err != nil {
		t.Fatalf("list claims: %v", err)
	}
	if len(left) != 1 || left[0].InboundId != 2 {
		t.Fatalf("claims after detaching from inbound 1 = %+v, want only inbound 2", left)
	}
}

func TestSeedNodePanelsClaimsWhatEachMasterAlreadyHasHere(t *testing.T) {
	openPanelDB(t)
	nodeID := 9
	mustCreate(t,
		&model.Inbound{Id: 1, Tag: "local", Port: 1001, Protocol: model.VLESS},
		&model.Inbound{Id: 2, Tag: "mirrored", Port: 1002, Protocol: model.VLESS, NodeID: &nodeID},
		&model.ClientRecord{Id: 1, Email: "from-a", ReplicaOwnerGuid: "guid-a"},
		&model.ClientRecord{Id: 2, Email: "own"},
		&model.ClientInbound{ClientId: 1, InboundId: 1},
		&model.ClientInbound{ClientId: 1, InboundId: 2},
		&model.ClientInbound{ClientId: 2, InboundId: 1},
	)
	if err := db.Where("seeder_name = ?", nodePanelSeeder).Delete(&model.HistoryOfSeeders{}).Error; err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := seedNodePanels(); err != nil {
			t.Fatalf("seed: %v", err)
		}
	}
	var panels []model.NodePanel
	var claims []model.NodePanelClient
	if err := db.Find(&panels).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Find(&claims).Error; err != nil {
		t.Fatal(err)
	}
	if len(panels) != 1 || panels[0].Guid != "guid-a" || panels[0].State != model.NodePanelActive || panels[0].LastSeenAt != 0 {
		t.Fatalf("panels = %+v, want one unseen active panel for guid-a", panels)
	}
	want := model.NodePanelClient{PanelId: panels[0].Id, InboundId: 1, ClientId: 1}
	if len(claims) != 1 || claims[0] != want {
		t.Fatalf("claims = %+v, want only %+v: the mirrored inbound and the node's own client are not the panel's", claims, want)
	}
}
