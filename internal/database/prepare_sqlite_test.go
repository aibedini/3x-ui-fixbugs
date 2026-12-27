package database

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPrepareSQLiteForMigration(t *testing.T) {
	t.Run("rejects non-panel database", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "random.db")
		gdb, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		if err := gdb.Exec("CREATE TABLE notes(id integer primary key, body text)").Error; err != nil {
			t.Fatalf("create table: %v", err)
		}
		closeGorm(gdb)

		err = PrepareSQLiteForMigration(dbPath)
		if err == nil {
			t.Fatal("PrepareSQLiteForMigration accepted a non-panel database, want error")
		}
		if !strings.Contains(err.Error(), "not a 3x-ui panel database") {
			t.Fatalf("error = %q, want it to contain %q", err.Error(), "not a 3x-ui panel database")
		}
	})

	t.Run("upgrades old panel schema", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "old.db")
		gdb, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		if err := gdb.AutoMigrate(&model.User{}, &model.Setting{}, &model.Inbound{}); err != nil {
			t.Fatalf("automigrate legacy subset: %v", err)
		}
		closeGorm(gdb)

		if err := PrepareSQLiteForMigration(dbPath); err != nil {
			t.Fatalf("PrepareSQLiteForMigration rejected an old panel database: %v", err)
		}

		check, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatalf("reopen sqlite: %v", err)
		}
		defer closeGorm(check)
		sqlDB, err := check.DB()
		if err != nil {
			t.Fatalf("sql db: %v", err)
		}
		for _, table := range []string{"client_groups", "client_global_traffics", "outbound_subscriptions"} {
			exists, err := sqliteTableExists(t.Context(), sqlDB, table)
			if err != nil {
				t.Fatal(err)
			}
			if !exists {
				t.Errorf("table %s was not created by the schema upgrade", table)
			}
		}
	})

	// A clients table in an older shape makes AutoMigrate rebuild it, which SQLite
	// refuses while a trigger on client_inbounds still reads that table.
	t.Run("rebuilds clients beside the owner triggers", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "panel.db")
		if err := InitDB(dbPath); err != nil {
			t.Fatalf("init panel database: %v", err)
		}
		client := model.ClientRecord{Email: "kept@example.test", SubID: "sub-kept"}
		if err := GetDB().Create(&client).Error; err != nil {
			t.Fatalf("create client: %v", err)
		}
		inbound := model.Inbound{Tag: "in-443-tcp", Port: 443, Protocol: model.VLESS, Settings: `{"clients":[{"email":"kept@example.test","id":"b831381d-6324-4d53-ad4f-8cda48b30811"}],"decryption":"none"}`}
		if err := GetDB().Create(&inbound).Error; err != nil {
			t.Fatalf("create inbound: %v", err)
		}
		if err := GetDB().Create(&model.ClientInbound{ClientId: client.Id, InboundId: inbound.Id}).Error; err != nil {
			t.Fatalf("create membership: %v", err)
		}
		if err := CloseDB(); err != nil {
			t.Fatalf("close panel database: %v", err)
		}

		gdb, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Discard})
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		if err := gdb.Transaction(func(tx *gorm.DB) error {
			var ddl string
			if err := tx.Raw("SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'clients'").Scan(&ddl).Error; err != nil {
				return err
			}
			older := strings.Replace(ddl, "`limit_ip` integer", "`limit_ip` text", 1)
			if older == ddl {
				t.Fatalf("clients DDL has no integer limit_ip column: %s", ddl)
			}
			for _, statement := range []string{
				"PRAGMA writable_schema = ON",
				"UPDATE sqlite_master SET sql = '" + strings.ReplaceAll(older, "'", "''") + "' WHERE type = 'table' AND name = 'clients'",
				"PRAGMA writable_schema = OFF",
			} {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatalf("age the clients table: %v", err)
		}
		closeGorm(gdb)

		if err := PrepareSQLiteForMigration(dbPath); err != nil {
			t.Fatalf("PrepareSQLiteForMigration: %v", err)
		}

		if err := InitDB(dbPath); err != nil {
			t.Fatalf("open the prepared database: %v", err)
		}
		defer func() { _ = CloseDB() }()
		var emails []string
		if err := GetDB().Table("clients").Joins("JOIN client_inbounds ON client_inbounds.client_id = clients.id").
			Pluck("clients.email", &emails).Error; err != nil {
			t.Fatal(err)
		}
		if len(emails) != 1 || emails[0] != "kept@example.test" {
			t.Fatalf("clients after import = %v, want kept@example.test", emails)
		}
		err = GetDB().Create(&model.ClientInbound{ClientId: client.Id + 1, InboundId: inbound.Id}).Error
		if err == nil || !strings.Contains(err.Error(), "client membership has no owner") {
			t.Fatalf("membership without a client: err = %v, want the owner guard back", err)
		}
	})
}
