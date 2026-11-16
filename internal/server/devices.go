package server

import (
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"workshop-spawner/internal/devices"
)

type deviceView struct {
	Name        string            `json:"name"`
	Attrs       map[string]string `json:"attrs"`
	BootSafe    bool              `json:"bootSafe"`
	Passthrough bool              `json:"passthrough"`
	Managed     bool              `json:"managed"`
}

func (s *Server) instanceFor(pid, name string) (string, error) {
	entry, ok := s.findEntry(pid, name)
	if !ok {
		return "", errNotFound
	}
	if s.LXD == nil {
		return "", errLXDDisabled
	}
	if entry.Stats == nil || entry.Stats.Instance == "" {
		return "", errNoInstance
	}
	return entry.Stats.Instance, nil
}

type apiErr string

func (e apiErr) Error() string { return string(e) }

const (
	errNotFound    = apiErr("workshop not found in inventory")
	errLXDDisabled = apiErr("LXD integration is disabled (set lxd-enabled=true)")
	errNoInstance  = apiErr("no LXD instance matched this workshop yet; try Refresh now")
)

func (s *Server) apiDevices(w http.ResponseWriter, r *http.Request) {
	instance, err := s.instanceFor(r.PathValue("pid"), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	inst, err := s.LXD.GetInstance(r.Context(), instance)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	var views []deviceView
	for name, attrs := range inst.Devices {
		views = append(views, deviceView{
			Name:        name,
			Attrs:       attrs,
			BootSafe:    devices.IsBootSafe(attrs),
			Passthrough: devices.IsPassthrough(attrs),
			Managed:     strings.HasPrefix(name, "spawner-"),
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Name < views[j].Name })
	writeOK(w, map[string]any{
		"instance": instance,
		"devices":  views,
		"serials":  devices.Scan(r.Context()),
	})
}

func (s *Server) apiDeviceAttach(w http.ResponseWriter, r *http.Request) {
	instance, err := s.instanceFor(r.PathValue("pid"), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeBody(r, &body); err != nil || body.Path == "" {
		writeError(w, http.StatusBadRequest, "path required")
		return
	}
	var found *devices.Serial
	for _, sr := range devices.Scan(r.Context()) {
		if sr.Path == body.Path {
			found = &sr
			break
		}
	}
	if found == nil {
		writeError(w, http.StatusBadRequest, "device not present on the host: "+body.Path)
		return
	}
	var devName string
	var dev map[string]string
	if found.VendorID != "" && found.ProductID != "" {
		devName = "spawner-" + found.VendorID + "-" + found.ProductID
		dev = devices.HotplugDevice(found.VendorID, found.ProductID, s.Cfg.UID, s.Cfg.GID)
	} else {
		devName = "spawner-" + filepath.Base(found.Path)
		dev = devices.CharDevice(found.Path, found.Major, found.Minor, s.Cfg.UID, s.Cfg.GID)
	}
	if err := s.LXD.PatchDevices(r.Context(), instance, map[string]any{devName: dev}); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"device": devName, "type": dev["type"]})
}

func (s *Server) apiDeviceDetach(w http.ResponseWriter, r *http.Request) {
	instance, err := s.instanceFor(r.PathValue("pid"), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Device string `json:"device"`
	}
	if err := decodeBody(r, &body); err != nil || body.Device == "" {
		writeError(w, http.StatusBadRequest, "device required")
		return
	}
	inst, err := s.LXD.GetInstance(r.Context(), instance)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	attrs, ok := inst.Devices[body.Device]
	if !ok {
		writeError(w, http.StatusNotFound, "device not found on instance")
		return
	}
	if !devices.IsPassthrough(attrs) {
		writeError(w, http.StatusBadRequest, "refusing to remove a workshop-managed device (mounts, tunnels, etc.)")
		return
	}
	if err := s.LXD.PatchDevices(r.Context(), instance, map[string]any{body.Device: nil}); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, nil)
}

func (s *Server) apiDeviceMakeSafe(w http.ResponseWriter, r *http.Request) {
	instance, err := s.instanceFor(r.PathValue("pid"), r.PathValue("name"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	var body struct {
		Device string `json:"device"`
	}
	if err := decodeBody(r, &body); err != nil || body.Device == "" {
		writeError(w, http.StatusBadRequest, "device required")
		return
	}
	inst, err := s.LXD.GetInstance(r.Context(), instance)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	attrs, ok := inst.Devices[body.Device]
	if !ok {
		writeError(w, http.StatusNotFound, "device not found on instance")
		return
	}
	plan, kind, err := devices.MakeSafePlan(attrs, devices.Scan(r.Context()), s.Cfg.UID, s.Cfg.GID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.LXD.PatchDevices(r.Context(), instance, map[string]any{body.Device: plan}); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, map[string]any{"kind": kind})
}
