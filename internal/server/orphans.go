package server

import (
	"context"
	"net/http"
	"time"
)

func (s *Server) apiOrphanRemove(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var body struct {
		Confirm string `json:"confirm"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.Confirm != name {
		writeError(w, http.StatusBadRequest, "remove requires confirmation with the instance name")
		return
	}
	found := false
	for _, o := range s.Agg.Snapshot().Orphans {
		if o.Instance == name {
			found = true
			break
		}
	}
	if !found {
		writeError(w, http.StatusNotFound, "orphaned instance not found in inventory")
		return
	}
	if s.LXD == nil {
		writeError(w, http.StatusBadRequest, errLXDDisabled.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if err := s.LXD.DeleteInstance(ctx, name); err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeOK(w, nil)
}
