package wsd

import "time"

type Project struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

type HealthCheck struct {
	Timestamp time.Time `json:"timestamp"`
	Message   string    `json:"message,omitempty"`
	Code      string    `json:"code,omitempty"`
}

type PlugRef struct {
	ProjectID string `json:"project-id"`
	Workshop  string `json:"workshop"`
	Sdk       string `json:"sdk"`
	Name      string `json:"plug"`
}

type Mount struct {
	Plug           PlugRef `json:"plug"`
	HostSource     string  `json:"host-source,omitempty"`
	WorkshopSource string  `json:"workshop-source,omitempty"`
	WorkshopTarget string  `json:"workshop-target"`
}

type Endpoint struct {
	Protocol string `json:"protocol"`
	Path     string `json:"path,omitempty"`
	Host     string `json:"host,omitempty"`
	Port     uint16 `json:"port,omitempty"`
}

type Tunnel struct {
	Plug PlugRef  `json:"plug"`
	From Endpoint `json:"from"`
	To   Endpoint `json:"to"`
}

type Sdk struct {
	Name        string       `json:"name"`
	Version     string       `json:"version,omitempty"`
	Channel     string       `json:"channel"`
	Source      string       `json:"source"`
	Revision    string       `json:"revision"`
	BuiltAt     time.Time    `json:"built-at"`
	InstalledAt time.Time    `json:"installed-at"`
	Health      *HealthCheck `json:"health-check,omitempty"`
	Mounts      []*Mount     `json:"mounts,omitempty"`
	Tunnels     []*Tunnel    `json:"tunnels,omitempty"`
}

type WorkshopInfo struct {
	ProjectID string   `json:"project-id"`
	Name      string   `json:"name"`
	Base      string   `json:"base"`
	Runtime   string   `json:"runtime"`
	Status    string   `json:"status"`
	Sdks      []*Sdk   `json:"sdks,omitempty"`
	Hostname  string   `json:"hostname,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

type WorkshopFile struct {
	ProjectID string `json:"project-id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
}

type Workshops struct {
	Workshops []*WorkshopInfo `json:"workshops"`
	Files     []*WorkshopFile `json:"files"`
}

type Workshop struct {
	WorkshopInfo
	Path string `json:"path"`
}

type Action struct {
	Script string `json:"script"`
}

type TaskProgress struct {
	Label string `json:"label"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

type Task struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Summary   string         `json:"summary"`
	Status    string         `json:"status"`
	Log       []string       `json:"log,omitempty"`
	Progress  TaskProgress   `json:"progress"`
	SpawnTime time.Time      `json:"spawn-time,omitempty"`
	ReadyTime time.Time      `json:"ready-time,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

type Change struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Summary   string    `json:"summary"`
	Status    string    `json:"status"`
	Tasks     []*Task   `json:"tasks,omitempty"`
	Ready     bool      `json:"ready"`
	Err       string    `json:"err,omitempty"`
	SpawnTime time.Time `json:"spawn-time,omitempty"`
	ReadyTime time.Time `json:"ready-time,omitempty"`
}

type SdkRevision struct {
	Channel      string     `json:"channel"`
	Track        string     `json:"track"`
	Risk         string     `json:"risk"`
	Revision     string     `json:"revision"`
	BuiltAt      *time.Time `json:"built-at,omitempty"`
	UploadedAt   *time.Time `json:"uploaded-at,omitempty"`
	ReleasedAt   *time.Time `json:"released-at,omitempty"`
	Version      string     `json:"version,omitempty"`
	Base         string     `json:"base,omitempty"`
	Arch         string     `json:"arch,omitempty"`
	DownloadSize uint64     `json:"download-size,omitzero"`
}

type StoreAccount struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display-name"`
	Validation  string `json:"validation,omitempty"`
}

type SdkInstalled struct {
	ProjectPath string `json:"project-path"`
	Workshop    string `json:"workshop"`
	Channel     string `json:"channel,omitempty"`
	Base        string `json:"base,omitempty"`
	Arch        string `json:"architecture,omitempty"`
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Revision    string `json:"revision"`
	Size        uint64 `json:"size,omitempty"`
}

type SdkFullInfo struct {
	Name        string         `json:"name"`
	PackageID   string         `json:"package-id,omitempty"`
	Title       string         `json:"title,omitempty"`
	Summary     string         `json:"summary,omitempty"`
	Description string         `json:"description,omitempty"`
	License     string         `json:"license,omitempty"`
	Website     string         `json:"website,omitempty"`
	Publisher   *StoreAccount  `json:"publisher,omitempty"`
	Channels    []*SdkRevision `json:"channels,omitempty"`
	Installed   []SdkInstalled `json:"installed,omitempty"`
}

type SdkSummary struct {
	Name        string        `json:"name"`
	PackageID   string        `json:"package-id,omitempty"`
	Summary     string        `json:"summary,omitempty"`
	Description string        `json:"description,omitempty"`
	License     string        `json:"license,omitempty"`
	Publisher   *StoreAccount `json:"publisher,omitempty"`
	Channel     string        `json:"channel"`
	Track       string        `json:"track"`
	Risk        string        `json:"risk"`
	Revision    string        `json:"revision"`
	ReleasedAt  *time.Time    `json:"released-at,omitempty"`
	Version     string        `json:"version,omitempty"`
	Base        string        `json:"base,omitempty"`
	Arch        string        `json:"arch,omitempty"`
}

type SysInfo struct {
	Version string `json:"version,omitempty"`
	BootID  string `json:"boot-id,omitempty"`
}

type ExecOptions struct {
	Command     []string
	Environment map[string]string
	WorkingDir  string
	UserID      *int
	GroupID     *int
	Timeout     time.Duration
}

type ExecResult struct {
	Stdout    string
	Stderr    string
	ExitCode  int
	ChangeID  string
	Truncated bool
}
