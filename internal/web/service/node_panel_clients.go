package service

import (
	"strconv"
	"strings"

	"github.com/mhsanaei/3x-ui/v3/internal/database/model"

	"gorm.io/gorm"
)

// ClientPanel names a connected panel on the clients page.
type ClientPanel struct {
	Id    int    `json:"id" example:"1"`
	Name  string `json:"name" example:"office-panel"`
	State string `json:"state" example:"active"`
}

func listClientPanels(db *gorm.DB) ([]ClientPanel, error) {
	out := []ClientPanel{}
	err := db.Model(&model.NodePanel{}).Select("id", "name", "state").Order("id").Scan(&out).Error
	return out, err
}

// fillClientPanels sets which panels have each row of one page.
func fillClientPanels(db *gorm.DB, items []ClientSlim) error {
	if len(items) == 0 {
		return nil
	}
	emails := make([]string, len(items))
	for i := range items {
		emails[i] = items[i].Email
	}
	var rows []struct {
		Email   string
		PanelId int
	}
	err := db.Table("node_panel_clients AS claim").Select("DISTINCT client.email AS email, claim.panel_id AS panel_id").
		Joins("JOIN clients AS client ON client.id = claim.client_id").
		Where("client.email IN ?", emails).Order("claim.panel_id").Scan(&rows).Error
	if err != nil {
		return err
	}
	byEmail := map[string][]int{}
	for _, row := range rows {
		byEmail[row.Email] = append(byEmail[row.Email], row.PanelId)
	}
	for i := range items {
		items[i].Panels = byEmail[items[i].Email]
	}
	return nil
}

// panelCond is the clients page's panel filter over the client alias c.
func panelCond(filter string) (string, []any) {
	var conds []string
	var args []any
	var ids []int
	for _, value := range strings.Split(filter, ",") {
		value = strings.TrimSpace(value)
		if value == "none" {
			conds = append(conds, "NOT EXISTS (SELECT 1 FROM node_panel_clients p WHERE p.client_id = c.id)")
		} else if id, err := strconv.Atoi(value); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		conds = append(conds, "EXISTS (SELECT 1 FROM node_panel_clients p WHERE p.client_id = c.id AND p.panel_id IN ?)")
		args = append(args, ids)
	}
	if len(conds) == 0 {
		return "", nil
	}
	return "(" + strings.Join(conds, " OR ") + ")", args
}
