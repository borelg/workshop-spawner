package server

import (
	"strconv"
	"sync"
	"time"
)

type Step struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type Job struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Status    string    `json:"status"`
	Steps     []Step    `json:"steps"`
	Error     string    `json:"error,omitempty"`
	Result    any       `json:"result,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

type JobManager struct {
	mu   sync.Mutex
	jobs map[string]*Job
	next int
}

func NewJobManager() *JobManager {
	return &JobManager{jobs: make(map[string]*Job)}
}

func (m *JobManager) New(kind string, steps []string) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	id := time.Now().Format("20060102") + "-" + strconv.Itoa(m.next)
	job := &Job{ID: id, Kind: kind, Status: "running", CreatedAt: time.Now()}
	for _, s := range steps {
		job.Steps = append(job.Steps, Step{Name: s, Status: "pending"})
	}
	m.jobs[id] = job
	return job
}

func (m *JobManager) Get(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	return *job, true
}

func (m *JobManager) Step(id, name, status, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return
	}
	for i := range job.Steps {
		if job.Steps[i].Name == name {
			job.Steps[i].Status = status
			job.Steps[i].Detail = detail
			return
		}
	}
}

func (m *JobManager) SetResult(id string, result any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if job, ok := m.jobs[id]; ok {
		job.Result = result
	}
}

func (m *JobManager) Finish(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return
	}
	if err != nil {
		job.Status = "error"
		job.Error = err.Error()
		for i := range job.Steps {
			if job.Steps[i].Status == "running" {
				job.Steps[i].Status = "error"
			}
		}
		return
	}
	job.Status = "done"
}
