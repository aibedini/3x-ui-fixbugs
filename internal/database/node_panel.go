package database

import (
	"strconv"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const nodePanelPruneTrigger = "node_panel_clients_prune"

// ensureNodePanelPruneGuard drops a panel's claim in the same statement that
// removes the membership, whichever code path removes it.
func ensureNodePanelPruneGuard() error {
	return db.Transaction(func(tx *gorm.DB) error {
		statements := []string{
			`CREATE TRIGGER IF NOT EXISTS ` + nodePanelPruneTrigger + ` AFTER DELETE ON client_inbounds
				BEGIN DELETE FROM node_panel_clients WHERE inbound_id = OLD.inbound_id AND client_id = OLD.client_id; END`,
		}
		if tx.Name() == DialectPostgres {
			statements = []string{
				`CREATE OR REPLACE FUNCTION prune_node_panel_client() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					DELETE FROM node_panel_clients WHERE inbound_id = OLD.inbound_id AND client_id = OLD.client_id;
					RETURN OLD;
				END $$`,
				"DROP TRIGGER IF EXISTS " + nodePanelPruneTrigger + " ON client_inbounds",
				"CREATE TRIGGER " + nodePanelPruneTrigger + ` AFTER DELETE ON client_inbounds
					FOR EACH ROW EXECUTE FUNCTION prune_node_panel_client()`,
			}
		}
		// Memberships removed while the trigger was absent leave claims behind.
		statements = append(statements, `DELETE FROM node_panel_clients WHERE NOT EXISTS (SELECT 1 FROM client_inbounds ci
			WHERE ci.inbound_id = node_panel_clients.inbound_id AND ci.client_id = node_panel_clients.client_id)`)
		for _, sql := range statements {
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

const nodePanelSeeder = "NodePanelsFromReplicaOwners"

// seedNodePanels records, once, the panels whose clients this node already holds,
// so each can see and cut off its own before it has declared anything.
func seedNodePanels() error {
	var done int64
	if err := db.Model(&model.HistoryOfSeeders{}).Where("seeder_name = ?", nodePanelSeeder).Count(&done).Error; err != nil || done > 0 {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var owners []string
		if err := tx.Model(&model.ClientRecord{}).Where("replica_owner_guid <> ''").
			Distinct("replica_owner_guid").Order("replica_owner_guid").Pluck("replica_owner_guid", &owners).Error; err != nil {
			return err
		}
		for i, guid := range owners {
			panel := model.NodePanel{Guid: guid, Name: "panel-" + strconv.Itoa(i+1), State: model.NodePanelActive, Epoch: 1}
			if err := tx.Where(model.NodePanel{Guid: guid}).FirstOrCreate(&panel).Error; err != nil {
				return err
			}
			var claims []model.NodePanelClient
			if err := tx.Table("client_inbounds AS link").
				Select("link.inbound_id AS inbound_id, link.client_id AS client_id").
				Joins("JOIN clients AS client ON client.id = link.client_id").
				Joins("JOIN inbounds AS inbound ON inbound.id = link.inbound_id").
				Where("client.replica_owner_guid = ? AND inbound.node_id IS NULL", guid).Scan(&claims).Error; err != nil {
				return err
			}
			for j := range claims {
				claims[j].PanelId = panel.Id
			}
			if len(claims) > 0 {
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(&claims, 200).Error; err != nil {
					return err
				}
			}
		}
		return tx.Create(&model.HistoryOfSeeders{SeederName: nodePanelSeeder}).Error
	})
}
