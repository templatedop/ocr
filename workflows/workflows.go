package workflows

import (
	"go.temporal.io/sdk/workflow"
	"go.temporal.io/sdk/worker"
)

// Registry manages workflow registration
type Registry struct {
	workflows map[string]interface{}
}

// NewRegistry creates a new workflow registry
func NewRegistry() *Registry {
	return &Registry{
		workflows: make(map[string]interface{}),
	}
}

// RegisterWorkflow adds a workflow to the registry with a specified name
func (r *Registry) RegisterWorkflow(name string, wf interface{}) {
	r.workflows[name] = wf
}

// RegisterWithWorker registers all workflows with a Temporal worker
func (r *Registry) RegisterWithWorker(w worker.Worker) {
	for name, wf := range r.workflows {
		w.RegisterWorkflowWithOptions(wf, workflow.RegisterOptions{
			Name: name,
		})
	}
}

// GetWorkflow returns a workflow by name
func (r *Registry) GetWorkflow(name string) (interface{}, bool) {
	wf, ok := r.workflows[name]
	return wf, ok
}

// GetAllWorkflows returns all registered workflows
func (r *Registry) GetAllWorkflows() map[string]interface{} {
	return r.workflows
}