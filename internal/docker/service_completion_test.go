package docker

import (
	"testing"
	"time"

	"github.com/moby/moby/api/types/swarm"
)

func TestSlotsCompletedUsesLatestTaskForEveryReplica(t *testing.T) {
	started := time.Unix(100, 0)
	template := swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "migration:v1"}}
	success := swarm.Task{
		Slot: 1, Meta: swarm.Meta{CreatedAt: started}, Spec: template,
		DesiredState: swarm.TaskStateShutdown, Status: swarm.TaskStatus{State: swarm.TaskStateComplete},
	}
	failed := success
	failed.CreatedAt = started.Add(time.Second)
	failed.Status.State = swarm.TaskStateFailed
	replacement := failed
	replacement.Status.State = swarm.TaskStateStarting
	second := success
	second.Slot = 2
	removed := success
	removed.DesiredState = swarm.TaskStateRemove
	update := template
	update.ForceUpdate++
	changedImage := swarm.TaskSpec{ContainerSpec: &swarm.ContainerSpec{Image: "migration:v2"}}

	for _, tt := range []struct {
		name     string
		tasks    []swarm.Task
		desired  uint64
		template swarm.TaskSpec
		want     bool
	}{
		{"complete", []swarm.Task{success}, 1, template, true},
		{"all slots complete", []swarm.Task{second, success}, 2, template, true},
		{"missing slot", []swarm.Task{success}, 2, template, false},
		{"latest task failed", []swarm.Task{failed, success}, 1, template, false},
		{"replacement starting", []swarm.Task{success, replacement}, 1, template, false},
		{"removed task", []swarm.Task{removed}, 1, template, false},
		{"force update", []swarm.Task{success}, 1, update, false},
		{"new image", []swarm.Task{success}, 1, changedImage, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := slotsCompleted(tt.tasks, tt.desired, tt.template); got != tt.want {
				t.Fatalf("slotsCompleted = %v, want %v", got, tt.want)
			}
		})
	}
}
