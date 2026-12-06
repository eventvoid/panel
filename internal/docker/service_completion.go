package docker

import (
	"context"

	"github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/swarm"
	"github.com/moby/moby/client"
)

func (c *Client) markCompletedServices(ctx context.Context, specs []swarm.Service, views []Service) error {
	filters := make(client.Filters)
	for i, s := range specs {
		policy := s.Spec.TaskTemplate.RestartPolicy
		if s.Spec.Mode.Replicated != nil && views[i].Desired > 0 && views[i].Running == 0 &&
			policy != nil && (policy.Condition == swarm.RestartPolicyConditionNone || policy.Condition == swarm.RestartPolicyConditionOnFailure) {
			filters.Add("service", s.ID)
		}
	}
	if len(filters) == 0 {
		return nil
	}
	history, err := c.api.TaskList(ctx, client.TaskListOptions{Filters: filters})
	if errdefs.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	byService := make(map[string][]swarm.Task)
	for _, task := range history.Items {
		byService[task.ServiceID] = append(byService[task.ServiceID], task)
	}
	for i, s := range specs {
		if tasks := byService[s.ID]; len(tasks) > 0 {
			views[i].Completed = slotsCompleted(tasks, views[i].Desired, s.Spec.TaskTemplate)
		}
	}
	return nil
}

func slotsCompleted(tasks []swarm.Task, desired uint64, template swarm.TaskSpec) bool {
	latest := make(map[int]swarm.Task)
	for _, task := range tasks {
		if task.Slot <= 0 || uint64(task.Slot) > desired {
			continue
		}
		prior, found := latest[task.Slot]
		if !found || task.CreatedAt.After(prior.CreatedAt) ||
			(task.CreatedAt.Equal(prior.CreatedAt) && task.Status.State != swarm.TaskStateComplete) {
			latest[task.Slot] = task
		}
	}
	if desired == 0 || uint64(len(latest)) != desired {
		return false
	}
	for _, task := range latest {
		if task.Status.State != swarm.TaskStateComplete || task.DesiredState == swarm.TaskStateRemove ||
			task.Spec.ForceUpdate != template.ForceUpdate || task.Spec.ContainerSpec == nil ||
			template.ContainerSpec == nil || task.Spec.ContainerSpec.Image != template.ContainerSpec.Image {
			return false
		}
	}
	return true
}
