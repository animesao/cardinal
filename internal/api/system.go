//go:build linux

package api

import (
	"net/http"

	"cardinal/internal/container"
)

func handleSystemPrune(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		writeError(w, 405, "method not allowed")
		return
	}
	pruneContainers := r.URL.Query().Get("containers") != "false"
	pruneImages := r.URL.Query().Get("images") != "false"
	removedContainers, removedImages, err := container.SystemPruneWithOptions(pruneContainers, pruneImages)
	if err != nil {
		writeError(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]interface{}{
		"ContainersDeleted": removedContainers,
		"ImagesDeleted":     removedImages,
		"SpaceReclaimed":    0,
	})
}
