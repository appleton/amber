package remoteaccess

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/appleton/amber/pkg/common/identity"
)

// AmberQA worktree development support: when this helper is spawned by a
// `amberqa desktop up` instance, /api/me advertises which worktree slot
// serves this app and which other slots are live, so the mobile app can offer
// jumping straight to another worktree's mobile surface. Constants mirror
// ui/packages/amberqa/src/worktree/shared.ts (portsForSlot, SLOT_COLORS)
// and slot.ts (SLOT_DIR, lock file shape).

const amberqaSlotDir = "/tmp/amber-worktree-slots"

// amberqaSlotColors mirrors SLOT_COLORS in amberqa's worktree/shared.ts.
var amberqaSlotColors = []string{
	"#2563eb",
	"#16a34a",
	"#7c3aed",
	"#db2777",
	"#ea580c",
	"#ca8a04",
	"#0891b2",
	"#dc2626",
}

// amberqaInstance is the /api/me payload describing this helper's amberqa
// worktree identity and the other live worktree slots on this machine.
type amberqaInstance struct {
	Slot int `json:"slot"`
	// WorktreeName is empty for the main workspace (slot 0).
	WorktreeName string        `json:"worktreeName,omitempty"`
	Color        string        `json:"color,omitempty"`
	Slots        []amberqaSlot `json:"slots"`
}

type amberqaSlot struct {
	Slot int    `json:"slot"`
	ID   string `json:"id"`
	// RemotePort is the slot's remote-access port (portsForSlot().remote).
	RemotePort int `json:"remotePort"`
}

type slotLock struct {
	ID  string `json:"id"`
	PID int    `json:"pid"`
}

// amberqaRemotePort mirrors portsForSlot().remote in worktree/shared.ts.
func amberqaRemotePort(slot int) int {
	return DefaultPort + slot*10
}

// amberqaSlotColor mirrors slotColor in worktree/shared.ts.
func amberqaSlotColor(slot int) string {
	if slot < 1 {
		slot = 1
	}
	return amberqaSlotColors[(slot-1)%len(amberqaSlotColors)]
}

// detectAmberQAInstance reports this helper's AmberQA worktree identity,
// or nil when the helper was not launched by `amberqa desktop up` (the
// AMBER_WORKTREE_ID env is the launch marker; production helpers never
// have it).
func detectAmberQAInstance() *amberqaInstance {
	return detectAmberQAInstanceIn(identity.ExistingPath(amberqaSlotDir, "/tmp/camber-worktree-slots"))
}

func detectAmberQAInstanceIn(slotDir string) *amberqaInstance {
	id := identity.Getenv("AMBER_WORKTREE_ID")
	if id == "" {
		return nil
	}
	slot, _ := strconv.Atoi(identity.Getenv("AMBER_WORKTREE_SLOT"))
	info := &amberqaInstance{
		Slot:  slot,
		Slots: listLiveSlots(slotDir),
	}
	if slot >= 1 {
		info.WorktreeName = id
		color := identity.Getenv("AMBERQA_DESKTOP_COLOR")
		if color == "" {
			color = identity.Getenv("VITE_AMBERQA_COLOR")
		}
		if color == "" {
			color = amberqaSlotColor(slot)
		}
		info.Color = color
	}
	return info
}

// listLiveSlots reads the amberqa slot-lock dir and returns slots whose
// owning process is still alive. A missing dir (non-amberqa machine, or no
// worktrees yet) yields an empty list.
func listLiveSlots(dir string) []amberqaSlot {
	slots := []amberqaSlot{}
	for slot := 1; slot <= 8; slot++ {
		data, err := os.ReadFile(filepath.Join(dir, "slot-"+strconv.Itoa(slot)+".lock"))
		if err != nil {
			continue
		}
		var lock slotLock
		if err := json.Unmarshal(data, &lock); err != nil || lock.ID == "" {
			continue
		}
		if !processAlive(lock.PID) {
			continue
		}
		slots = append(slots, amberqaSlot{
			Slot:       slot,
			ID:         lock.ID,
			RemotePort: amberqaRemotePort(slot),
		})
	}
	return slots
}

// processAlive checks pid liveness with signal 0. The slot dir is /tmp, so
// this path only runs on Unix-like systems where signal 0 is supported.
// EPERM means the process exists but belongs to another user — still alive.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = proc.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}
