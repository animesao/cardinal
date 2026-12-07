//go:build linux

package container

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"cardinal/internal/image"
	"cardinal/internal/log"
	"cardinal/internal/state"
)

func SystemPrune() error {
	removedContainers, removedImages, err := SystemPruneWithOptions(true, true)
	if err != nil {
		return err
	}
	removedVolumes := pruneUnusedVolumes()

	if removedContainers == 0 && removedImages == 0 && removedVolumes == 0 {
		fmt.Println("Nothing to prune")
	} else {
		if removedContainers > 0 {
			fmt.Printf("Removed %d container(s)\n", removedContainers)
		}
		if removedImages > 0 {
			fmt.Printf("Removed %d image(s)\n", removedImages)
		}
		if removedVolumes > 0 {
			fmt.Printf("Removed %d volume(s)\n", removedVolumes)
		}
	}
	return nil
}

// SystemPruneWithOptions removes only stopped containers and unreferenced
// images. Starts are serialized by systemMutationMu, and image references are
// rechecked immediately before every deletion.
func SystemPruneWithOptions(pruneContainers, pruneImages bool) (removedContainers, removedImages int, err error) {
	defer func() {
		LogAuditEvent(AuditEventPrune, "", "", err == nil, &AuditDetails{Labels: map[string]string{
			"containers":         strconv.FormatBool(pruneContainers),
			"images":             strconv.FormatBool(pruneImages),
			"removed_containers": strconv.Itoa(removedContainers),
			"removed_images":     strconv.Itoa(removedImages),
		}}, err)
	}()
	return systemPruneWithOptions(pruneContainers, pruneImages)
}

func systemPruneWithOptions(pruneContainers, pruneImages bool) (int, int, error) {
	systemMutationMu.Lock()
	defer systemMutationMu.Unlock()

	containers, err := List(true)
	if err != nil {
		return 0, 0, err
	}
	removedContainers := 0
	if pruneContainers {
		for _, c := range containers {
			if c.Status != Running {
				if err := c.Remove(false); err != nil {
					log.Error("Error removing container %s: %v", shortID(c.ID, 12), err)
					continue
				}
				removedContainers++
			}
		}
	}

	remaining, err := List(true)
	if err != nil {
		return removedContainers, 0, err
	}
	usedImages := make(map[string]bool)
	for _, c := range remaining {
		usedImages[c.ImageName+":"+c.ImageTag] = true
	}

	removedImages := 0
	if pruneImages {
		images, err := image.ListImages()
		if err != nil {
			return removedContainers, 0, err
		}
		for _, img := range images {
			key := img.Name + ":" + img.Tag
			if usedImages[key] {
				continue
			}
			// Recheck after any concurrent state change and immediately before
			// deletion. A running container is never removed by this path.
			latest, listErr := List(true)
			if listErr != nil {
				continue
			}
			inUse := false
			for _, c := range latest {
				if c.ImageName+":"+c.ImageTag == key {
					inUse = true
					break
				}
			}
			if inUse {
				continue
			}
			if err := image.RemoveImage(img.Name, img.Tag); err != nil {
				log.Error("Error removing image %s:%s: %v", img.Name, img.Tag, err)
				continue
			}
			removedImages++
		}
	}

	entries, err := os.ReadDir(state.OverlayDir())
	if err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			id := e.Name()
			if !state.FileExists(filepath.Join(state.ContainersDir(), id+".json")) {
				_ = os.RemoveAll(filepath.Join(state.OverlayDir(), id))
			}
		}
	}
	pruneEmptyLogs()
	return removedContainers, removedImages, nil
}

// pruneUnusedVolumes удаляет тома, на которые не ссылается ни один
// контейнер. RemoveVolume сам отказывается трогать занятый том, поэтому
// проверка тут - только чтобы не тратить время на заведомо занятые.
func pruneUnusedVolumes() int {
	volumes, err := ListVolumes()
	if err != nil {
		log.Error("Error listing volumes: %v", err)
		return 0
	}
	containers, _ := List(true)
	inUse := make(map[string]bool)
	for _, c := range containers {
		for _, v := range c.Volumes {
			inUse[state.ResolveVolume(v.Source)] = true
		}
	}

	pruned := 0
	for _, v := range volumes {
		if inUse[VolumeDir(v.Name)] {
			continue
		}
		if err := RemoveVolume(v.Name); err != nil {
			log.Error("Error removing volume %s: %v", v.Name, err)
			continue
		}
		pruned++
	}
	return pruned
}

func pruneEmptyLogs() {
	entries, _ := os.ReadDir(state.LogsDir())
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".log")
		if !state.FileExists(filepath.Join(state.ContainersDir(), id+".json")) {
			os.Remove(filepath.Join(state.LogsDir(), e.Name()))
		}
	}
}
