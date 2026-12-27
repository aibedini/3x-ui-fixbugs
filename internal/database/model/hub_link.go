package model

// Hub link states. Disconnected is the hub admin's cut; left is the linked panel's own.
const (
	HubLinkActive       = "active"
	HubLinkDisconnected = "disconnected"
	HubLinkLeft         = "left"
)

// HubLink is one panel connected to this server with its own node-sync token.
type HubLink struct {
	Id      int    `json:"id" gorm:"primaryKey;autoIncrement" example:"1"`
	Name    string `json:"name" gorm:"uniqueIndex;not null" example:"office-panel"`
	TokenId int    `json:"-" gorm:"index"`
	State   string `json:"state" gorm:"not null" example:"active"`
	// Epoch rises on every reactivation, telling the linked panel to push its roster again.
	Epoch        int    `json:"epoch" gorm:"not null" example:"1"`
	PanelGuid    string `json:"-"`
	PanelVersion string `json:"panelVersion" example:"v3.0.0"`
	LastSeenAt   int64  `json:"lastSeenAt" example:"1767225600000"`
	CreatedAt    int64  `json:"createdAt" gorm:"autoCreateTime:milli" example:"1767225600000"`
}

// HubLinkClient records that a link put this client on this inbound.
type HubLinkClient struct {
	LinkId    int `gorm:"primaryKey;autoIncrement:false"`
	InboundId int `gorm:"primaryKey;autoIncrement:false;index:idx_hub_link_clients_member,priority:1"`
	ClientId  int `gorm:"primaryKey;autoIncrement:false;index:idx_hub_link_clients_member,priority:2"`
}

// Why a hub refused a client.
const (
	HubNameUsedByPanel = "name_used_by_panel"
	HubNameUsedOnHub   = "name_used_on_hub"
	HubAddressInUse    = "address_in_use"
)

// HubLinkConflict is a client the hub refused from a link.
type HubLinkConflict struct {
	LinkId int    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Email  string `json:"email" gorm:"primaryKey" example:"alice"`
	Reason string `json:"reason" example:"name_used_by_panel"`
	SeenAt int64  `json:"seenAt" example:"1767225600000"`
}

// NodeHubRefusal is one of this panel's clients that the hub on NodeId refused.
type NodeHubRefusal struct {
	NodeId   int    `json:"nodeId" gorm:"primaryKey;autoIncrement:false" example:"1"`
	ClientId int    `json:"clientId" gorm:"primaryKey;autoIncrement:false" example:"7"`
	Email    string `json:"email" example:"alice"`
	Reason   string `json:"reason" example:"name_used_by_panel"`
	// Credential is a digest of the refused name and secrets; a change earns a retry.
	Credential string `json:"-"`
	InboundIds []int  `json:"-" gorm:"serializer:json"`
	SeenAt     int64  `json:"seenAt" example:"1767225600000"`
}
