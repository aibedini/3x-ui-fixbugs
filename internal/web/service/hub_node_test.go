package service

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database"
	"github.com/mhsanaei/3x-ui/v3/internal/database/dbtest"
	"github.com/mhsanaei/3x-ui/v3/internal/database/model"
	"github.com/mhsanaei/3x-ui/v3/internal/web/runtime"
	"github.com/mhsanaei/3x-ui/v3/internal/xray"

	"gorm.io/gorm"
)

const hubTestUUID = "22222222-2222-4222-8222-222222222222"

func hubSnapshot(epoch int, clients string, refused ...model.HubLinkConflict) *runtime.TrafficSnapshot {
	return &runtime.TrafficSnapshot{
		HubEpoch:   epoch,
		HubRefused: refused,
		Inbounds: []*model.Inbound{{
			Tag: "hub-in", Remark: "hub", Enable: true, Port: 24001, Protocol: model.VLESS,
			Settings: `{"decryption":"none","clients":[` + clients + `]}`, StreamSettings: `{"network":"tcp"}`,
		}},
	}
}

func hubNodeRow(t *testing.T) model.Node {
	t.Helper()
	var node model.Node
	if err := database.GetDB().First(&node, 1).Error; err != nil {
		t.Fatal(err)
	}
	return node
}

func hubNodeMerge(t *testing.T, snap *runtime.TrafficSnapshot) {
	t.Helper()
	if err := database.GetDB().Model(&model.Node{}).Where("id = ?", 1).Update("config_dirty", false).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := (&InboundService{}).SetRemoteTraffic(1, snap, false, false); err != nil {
		t.Fatalf("merge: %v", err)
	}
}

func hubAttached(t *testing.T) []string {
	t.Helper()
	emails := []string{}
	if err := database.GetDB().Table("client_inbounds AS link").Joins("JOIN clients AS client ON client.id = link.client_id").
		Joins("JOIN inbounds ON inbounds.id = link.inbound_id").Where("inbounds.node_id = ?", 1).
		Order("client.email").Pluck("client.email", &emails).Error; err != nil {
		t.Fatal(err)
	}
	return emails
}

func hubAttachAll(t *testing.T) {
	t.Helper()
	if _, err := AttachAllToHub(context.Background(), 1); err != nil {
		t.Fatalf("attach all: %v", err)
	}
}

func hubSettle(t *testing.T, snap *runtime.TrafficSnapshot) {
	t.Helper()
	if _, err := (&NodeService{}).SettleHubRefusals(context.Background(), 1, snap); err != nil {
		t.Fatalf("settle: %v", err)
	}
}

func setupHubNode(t *testing.T) {
	t.Helper()
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	node := &model.Node{
		Id: 1, Name: "hub", Scheme: "http", Address: "127.0.0.1", Port: 2053, BasePath: "/", ApiToken: "t",
		Enable: true, Status: "online", Guid: "hub-guid", Hub: true, AttachAllClients: true,
	}
	if err := database.GetDB().Create(node).Error; err != nil {
		t.Fatal(err)
	}
	hubNodeMerge(t, hubSnapshot(1, ""))
	if err := database.GetDB().Create(&model.ClientRecord{Email: "alice", UUID: hubTestUUID, Enable: true, SubID: "s1"}).Error; err != nil {
		t.Fatal(err)
	}
}

func TestHubNodeAttachesClientsAndDropsOnlyRefusedOnes(t *testing.T) {
	setupHubNode(t)
	if epoch := hubNodeRow(t).HubEpoch; epoch != 1 {
		t.Fatalf("epoch after first sync = %d", epoch)
	}
	hubAttachAll(t)
	if got := hubAttached(t); len(got) != 1 || got[0] != "alice" {
		t.Fatalf("attached = %v", got)
	}

	// An empty roster nobody explains keeps the client and asks for a new push.
	hubNodeMerge(t, hubSnapshot(1, ""))
	if got := hubAttached(t); len(got) != 1 {
		t.Fatalf("unexplained empty roster detached: %v", got)
	}
	if !hubNodeRow(t).ConfigDirty {
		t.Fatal("unexplained empty roster did not mark the node dirty")
	}

	refusal := model.HubLinkConflict{Email: "alice", Reason: model.HubNameUsedByPanel}
	refused := hubSnapshot(1, "", refusal)
	hubNodeMerge(t, refused)
	if got := hubAttached(t); len(got) != 0 {
		t.Fatalf("refused client still attached: %v", got)
	}
	var record model.ClientRecord
	if err := database.GetDB().Where("email = ?", "alice").First(&record).Error; err != nil || record.SyncOrphanedAt != 0 {
		t.Fatalf("the refused client must stay this panel's own: %+v, %v", record, err)
	}
	hubSettle(t, refused)
	hubAttachAll(t)
	if got := hubAttached(t); len(got) != 0 {
		t.Fatalf("refused client attached again: %v", got)
	}
	rows, err := (&NodeService{}).HubRefusals()
	if err != nil || len(rows) != 1 || rows[0].Email != "alice" || rows[0].Reason != model.HubNameUsedByPanel || rows[0].Suggestion != "alice-hub" {
		t.Fatalf("refusals = %+v, %v", rows, err)
	}

	// A rename is a new question, asked without anyone attaching the client again.
	if err := database.GetDB().Model(&record).Update("email", "alice-hub").Error; err != nil {
		t.Fatal(err)
	}
	hubSettle(t, refused)
	if got := hubAttached(t); len(got) != 1 || got[0] != "alice-hub" {
		t.Fatalf("renamed client not put back: %v", got)
	}
	if rows, err := (&NodeService{}).HubRefusals(); err != nil || len(rows) != 0 {
		t.Fatalf("refusals after rename = %+v, %v", rows, err)
	}
}

func TestHubNodeForgetsARefusalOfADetachedOrDeletedClient(t *testing.T) {
	setupHubNode(t)
	hubAttachAll(t)
	var inbound model.Inbound
	if err := database.GetDB().Where("node_id = ?", 1).First(&inbound).Error; err != nil {
		t.Fatal(err)
	}
	refused := hubSnapshot(1, "", model.HubLinkConflict{Email: "alice", Reason: model.HubNameUsedOnHub})
	if err := runSerializedTx(func(tx *gorm.DB) error { return recordHubRefusals(tx, 1, refused.HubRefused) }); err != nil {
		t.Fatal(err)
	}
	if err := forgetHubRefusals(1, []int{inbound.Id}); err != nil {
		t.Fatal(err)
	}
	var rows int64
	if database.GetDB().Model(&model.NodeHubRefusal{}).Count(&rows); rows != 0 {
		t.Fatalf("%d refusals after detach", rows)
	}
	if err := runSerializedTx(func(tx *gorm.DB) error { return recordHubRefusals(tx, 1, refused.HubRefused) }); err != nil {
		t.Fatal(err)
	}
	if err := database.GetDB().Where("email = ?", "alice").Delete(&model.ClientRecord{}).Error; err != nil {
		t.Fatal(err)
	}
	hubSettle(t, refused)
	if database.GetDB().Model(&model.NodeHubRefusal{}).Count(&rows); rows != 0 {
		t.Fatalf("%d refusals after delete", rows)
	}
}

func TestHubNodeNewEpochPushesBeforeItAdopts(t *testing.T) {
	setupHubNode(t)
	hubAttachAll(t)

	// A reconnected hub lists none of the clients, and says why with its epoch.
	hubNodeMerge(t, hubSnapshot(2, "", model.HubLinkConflict{Email: "alice"}))
	if got := hubAttached(t); len(got) != 1 {
		t.Fatalf("a new epoch adopted the emptied roster: %v", got)
	}
	node := hubNodeRow(t)
	if node.HubEpoch != 2 || !node.ConfigDirty {
		t.Fatalf("epoch %d dirty %v, want 2 and a pending push", node.HubEpoch, node.ConfigDirty)
	}
}

func TestHubNodeDeleteKeepsClients(t *testing.T) {
	setupHubNode(t)
	hubAttachAll(t)
	// Nothing listens on the node's port, so only a forced delete can proceed.
	if err := (&NodeService{}).DeleteHubNode(1, false); !errors.Is(err, ErrHubUnreachable) {
		t.Fatalf("delete with an unreachable hub = %v", err)
	}
	if err := (&NodeService{}).DeleteHubNode(1, true); err != nil {
		t.Fatalf("forced delete: %v", err)
	}
	var nodes, inbounds, clients int64
	db := database.GetDB()
	db.Model(&model.Node{}).Count(&nodes)
	db.Model(&model.Inbound{}).Count(&inbounds)
	db.Model(&model.ClientRecord{}).Count(&clients)
	if nodes != 0 || inbounds != 0 || clients != 1 {
		t.Fatalf("nodes %d inbounds %d clients %d, want 0 0 1", nodes, inbounds, clients)
	}
}

func TestHubRenameKeepsSubscriptionQuotaTrafficAndHistory(t *testing.T) {
	setupHubNode(t)
	db := database.GetDB()
	if err := db.Model(&model.ClientRecord{}).Where("email = ?", "alice").
		Updates(map[string]any{"total_gb": 1000, "expiry_time": 4102444800000}).Error; err != nil {
		t.Fatal(err)
	}
	hubAttachAll(t)
	if err := db.Model(&xray.ClientTraffic{}).Where("email = ?", "alice").Updates(map[string]any{"up": 7, "down": 9}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ClientTrafficWindow{Email: "alice", At: 1, Up: 3, Down: 4, Reason: "reset"}).Error; err != nil {
		t.Fatal(err)
	}
	hubNodeMerge(t, hubSnapshot(1, "", model.HubLinkConflict{Email: "alice", Reason: model.HubNameUsedByPanel}))

	_, failed, err := (&NodeService{}).RenameHubRefused(&HubRename{NodeId: 1, Items: []HubRenameItem{
		{Email: "alice", NewEmail: "alice-hub"}, {Email: "nobody", NewEmail: "x"},
	}})
	if err != nil || len(failed) != 1 {
		t.Fatalf("rename: failed %v, %v", failed, err)
	}
	var record model.ClientRecord
	if err := db.Where("email = ?", "alice-hub").First(&record).Error; err != nil {
		t.Fatal(err)
	}
	if record.SubID != "s1" || record.UUID != hubTestUUID || record.TotalGB != 1000 || record.ExpiryTime != 4102444800000 {
		t.Fatalf("renamed client = sub %q uuid %q quota %d expiry %d", record.SubID, record.UUID, record.TotalGB, record.ExpiryTime)
	}
	var traffic xray.ClientTraffic
	if err := db.Where("email = ?", "alice-hub").First(&traffic).Error; err != nil || traffic.Up != 7 || traffic.Down != 9 {
		t.Fatalf("traffic = %+v, %v", traffic, err)
	}
	var windows int64
	if db.Model(&model.ClientTrafficWindow{}).Where("email = ?", "alice-hub").Count(&windows); windows != 1 {
		t.Fatalf("history rows = %d", windows)
	}
	if got := hubAttached(t); len(got) != 1 || got[0] != "alice-hub" {
		t.Fatalf("attached after rename = %v", got)
	}
	if !hubNodeRow(t).ConfigDirty {
		t.Fatal("rename queued no push to the hub")
	}
}

func TestHubAttachAllSkipsClientsKnownOnlyFromAnOrdinaryNodeOfTheHub(t *testing.T) {
	setupHubNode(t)
	db := database.GetDB()
	nodeID := 2
	for _, row := range []any{
		&model.Node{Id: nodeID, Name: "old", Scheme: "http", Address: "127.0.0.1", Port: 2053, BasePath: "/", ApiToken: "t"},
		&model.Inbound{Id: 20, NodeID: &nodeID, Tag: "old-in", Port: 24001, Protocol: model.VLESS, Settings: `{"clients":[]}`},
		&model.Inbound{Id: 21, Tag: "local-in", Port: 24002, Protocol: model.VLESS, Settings: `{"clients":[]}`},
		&model.ClientRecord{Id: 50, Email: "foreign", UUID: "50505050-5050-4050-8050-505050505050", Enable: true},
		&model.ClientRecord{Id: 51, Email: "mine", UUID: "51515151-5151-4151-8151-515151515151", Enable: true},
		&model.ClientInbound{ClientId: 50, InboundId: 20},
		&model.ClientInbound{ClientId: 51, InboundId: 20},
		&model.ClientInbound{ClientId: 51, InboundId: 21},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	hubAttachAll(t)
	if got := hubAttached(t); !slices.Equal(got, []string{"alice", "mine"}) {
		t.Fatalf("attached = %v, want alice and mine", got)
	}
	twins, err := plainNodesOf(db, &model.Node{Address: "127.0.0.1", Port: 2053})
	if err != nil || len(twins) != 1 || twins[0].Name != "old" {
		t.Fatalf("ordinary nodes of the hub = %+v, %v", twins, err)
	}
}

func TestHubCleanupStopsWhenThePanelIsBack(t *testing.T) {
	dbtest.InitDB(t, filepath.Join(t.TempDir(), "x-ui.db"))
	inbound, _, err := (&InboundService{}).AddInbound(&model.Inbound{
		UserId: 1, Tag: "hub-in", Enable: true, Port: 24001, Protocol: model.VLESS,
		Settings: `{"decryption":"none","clients":[]}`, StreamSettings: `{"network":"tcp"}`, Sniffing: `{}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	hub := &HubService{}
	code, err := hub.AddLink("z1", "http://hub.example.com:2053")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, _, err := hub.ReplaceRoster(ctx, code.Id, inbound.Id, `{"clients":[{"id":"`+hubTestUUID+`","email":"alice","enable":true}]}`); err != nil {
		t.Fatal(err)
	}
	// The state a reconnect leaves while the cleanup of the cut is still running.
	if _, _, err := hub.evict(ctx, code.Id); err != nil {
		t.Fatalf("overtaken cleanup: %v", err)
	}
	if view, err := hub.View(code.Id); err != nil || !view.Has("alice") {
		t.Fatalf("the overtaken cleanup removed a client of a connected panel: %v", err)
	}
}

func TestHubViewHidesProxyAccounts(t *testing.T) {
	view := &HubView{}
	got, err := view.Inbound(&model.Inbound{Protocol: model.Mixed, Settings: `{"auth":"password","accounts":[{"user":"u","pass":"p"}]}`})
	if err != nil {
		t.Fatal(err)
	}
	fields, _ := settingsObject(got.Settings)
	if accounts, ok := fields["accounts"].([]any); !ok || len(accounts) != 0 || fields["clients"] != nil {
		t.Fatalf("settings shown to a link = %s", got.Settings)
	}
}
