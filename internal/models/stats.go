package models

// ServersByState contains server counts grouped by lifecycle state.
type ServersByState struct {
	Queued    int64 `json:"queued"`
	Preparing int64 `json:"preparing"`
	Starting  int64 `json:"starting"`
	Available int64 `json:"available"`
	Ingame    int64 `json:"ingame"`
	Stopping  int64 `json:"stopping"`
	Stopped   int64 `json:"stopped"`
}

// ServerStats summarizes server capacity and lifecycle state.
type ServerStats struct {
	Total   int64          `json:"total"`
	Active  int64          `json:"active"`
	ByState ServersByState `json:"by_state"`
}

// PlayerStats summarizes current player usage and capacity.
type PlayerStats struct {
	Online             int64   `json:"online"`
	Capacity           int64   `json:"capacity"`
	UtilizationPercent float64 `json:"utilization_percent"`
}

// GroupStats summarizes server group counts.
type GroupStats struct {
	Total  int64 `json:"total"`
	Active int64 `json:"active"`
}

// PersistentStats summarizes persistent server counts.
type PersistentStats struct {
	Total  int64 `json:"total"`
	Active int64 `json:"active"`
}

// ServerhostStats summarizes serverhost availability and memory capacity.
type ServerhostStats struct {
	Total               int64 `json:"total"`
	Active              int64 `json:"active"`
	TotalMemoryCapacity int64 `json:"total_memory_capacity_mb"`
}

// ResourceStats summarizes allocated and consumed compute resources.
type ResourceStats struct {
	MemoryAllocatedMB int64   `json:"memory_allocated_mb"`
	MemoryUsedMB      float64 `json:"memory_used_mb"`
	AverageCPUPercent float64 `json:"average_cpu_percent"`
}

// HealthStatus summarizes the health of the server fleet.
type HealthStatus struct {
	Status               string  `json:"status"`
	HealthyServerPercent float64 `json:"healthy_server_percent"`
}

// CloudStats aggregates network-wide operational statistics.
type CloudStats struct {
	Servers           ServerStats     `json:"servers"`
	Players           PlayerStats     `json:"players"`
	ServerGroups      GroupStats      `json:"server_groups"`
	PersistentServers PersistentStats `json:"persistent_servers"`
	Serverhosts       ServerhostStats `json:"serverhosts"`
	Resources         ResourceStats   `json:"resources"`
	Health            HealthStatus    `json:"health"`
}
