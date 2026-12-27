package database

import "gorm.io/gorm"

const hubLinkPruneTrigger = "hub_link_clients_prune"

// ensureHubLinkPruneGuard drops a link's claim in the same statement that removes
// the membership, whichever code path removes it.
func ensureHubLinkPruneGuard() error {
	return db.Transaction(func(tx *gorm.DB) error {
		statements := []string{
			`CREATE TRIGGER IF NOT EXISTS ` + hubLinkPruneTrigger + ` AFTER DELETE ON client_inbounds
				BEGIN DELETE FROM hub_link_clients WHERE inbound_id = OLD.inbound_id AND client_id = OLD.client_id; END`,
		}
		if tx.Name() == DialectPostgres {
			statements = []string{
				`CREATE OR REPLACE FUNCTION prune_hub_link_client() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					DELETE FROM hub_link_clients WHERE inbound_id = OLD.inbound_id AND client_id = OLD.client_id;
					RETURN OLD;
				END $$`,
				"DROP TRIGGER IF EXISTS " + hubLinkPruneTrigger + " ON client_inbounds",
				"CREATE TRIGGER " + hubLinkPruneTrigger + ` AFTER DELETE ON client_inbounds
					FOR EACH ROW EXECUTE FUNCTION prune_hub_link_client()`,
			}
		}
		// Memberships removed while the trigger was absent leave claims behind.
		statements = append(statements, `DELETE FROM hub_link_clients WHERE NOT EXISTS (SELECT 1 FROM client_inbounds ci
			WHERE ci.inbound_id = hub_link_clients.inbound_id AND ci.client_id = hub_link_clients.client_id)`)
		for _, sql := range statements {
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
