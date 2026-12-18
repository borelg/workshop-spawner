package server

import (
	"context"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"sync"
	"time"
)

const maxJobs = 500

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
	mu      sync.Mutex
	jobs    map[string]*Job
	cancels map[string]context.CancelFunc
	next    int
}

func NewJobManager() *JobManager {
	return &JobManager{
		jobs:    make(map[string]*Job),
		cancels: make(map[string]context.CancelFunc),
	}
}

func (m *JobManager) New(kind string, steps []string) *Job {
	m.mu.Lock()
	m.next++
	id := time.Now().Format("20060102") + "-" + strconv.Itoa(m.next)
	job := &Job{ID: id, Kind: kind, Status: "running", CreatedAt: time.Now()}
	for _, s := range steps {
		job.Steps = append(job.Steps, Step{Name: s, Status: "pending"})
	}
	m.jobs[id] = job
	orphans := m.pruneLocked(time.Now())
	m.mu.Unlock()
	for _, cancel := range orphans {
		cancel()
	}
	return job
}

func (m *JobManager) pruneLocked(now time.Time) []context.CancelFunc {
	var orphans []context.CancelFunc
	for id, j := range m.jobs {
		if j.Status != "running" && now.Sub(j.CreatedAt) > time.Hour {
			delete(m.jobs, id)
			delete(m.cancels, id)
		}
	}
	for len(m.jobs) > maxJobs {
		oldest := ""
		var oldestAt time.Time
		for id, j := range m.jobs {
			if j.Status == "running" {
				continue
			}
			if oldest == "" || j.CreatedAt.Before(oldestAt) {
				oldest, oldestAt = id, j.CreatedAt
			}
		}
		if oldest == "" {
			for id, j := range m.jobs {
				if oldest == "" || j.CreatedAt.Before(oldestAt) {
					oldest, oldestAt = id, j.CreatedAt
				}
			}
		}
		if j := m.jobs[oldest]; j.Status == "running" {
			if cancel := m.cancels[oldest]; cancel != nil {
				orphans = append(orphans, cancel)
			}
		}
		delete(m.jobs, oldest)
		delete(m.cancels, oldest)
	}
	return orphans
}

// stepLabels names one job step per target. Step updates are keyed by name,
// so labels must be unique: a workshop name alone when it is unique, else
// qualified by its project folder (and a counter as a last resort).
func stepLabels[T any](targets []T, key func(T) (name, path string)) []string {
	count := map[string]int{}
	for _, t := range targets {
		n, _ := key(t)
		count[n]++
	}
	labels := make([]string, len(targets))
	used := map[string]bool{}
	for i, t := range targets {
		n, path := key(t)
		label := n
		if count[n] > 1 {
			label = n + " (" + filepath.Base(path) + ")"
		}
		for k := 2; used[label]; k++ {
			label = n + " (" + filepath.Base(path) + " " + strconv.Itoa(k) + ")"
		}
		used[label] = true
		labels[i] = label
	}
	return labels
}

func (m *JobManager) List() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	for _, job := range m.jobs {
		out = append(out, copyJob(job))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out
}

func (m *JobManager) RegisterCancel(id string, cancel context.CancelFunc) {
	m.mu.Lock()
	m.cancels[id] = cancel
	job, ok := m.jobs[id]
	late := !ok || job.Status != "running"
	m.mu.Unlock()
	if late {
		cancel()
	}
}

func (m *JobManager) Cancel(id string) bool {
	m.mu.Lock()
	job, ok := m.jobs[id]
	if !ok || job.Status != "running" {
		m.mu.Unlock()
		return false
	}
	job.Status = "error"
	job.Error = "cancelled"
	for i := range job.Steps {
		if job.Steps[i].Status == "running" {
			job.Steps[i].Status = "error"
		}
	}
	cancel := m.cancels[id]
	delete(m.cancels, id)
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return true
}

func (m *JobManager) Get(id string) (Job, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok {
		return Job{}, false
	}
	return copyJob(job), true
}

func copyJob(job *Job) Job {
	out := *job
	out.Steps = append([]Step(nil), job.Steps...)
	out.Result = copyResult(job.Result)
	return out
}

func copyResult(v any) any {
	switch t := v.(type) {
	case nil:
		return nil
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[k] = copyResult(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = copyResult(val)
		}
		return out
	default:
		return copyValue(reflect.ValueOf(v)).Interface()
	}
}

func copyValue(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		// Keys are kept as-is: JSON payloads use string keys. Pointer or
		// TextMarshaler keys are unsupported; copying them would break
		// lookup identity.
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), copyValue(iter.Value()))
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(copyValue(v.Index(i)))
		}
		return out
	case reflect.Ptr:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(copyValue(v.Elem()))
		return out
	case reflect.Interface:
		if v.IsNil() {
			return v
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(copyValue(v.Elem()))
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(copyValue(v.Index(i)))
		}
		return out
	case reflect.Struct:
		// Structs with unexported fields are returned as-is: Result payloads
		// must be JSON-encodable structs with exported fields only.
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).PkgPath != "" {
				return v
			}
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			out.Field(i).Set(copyValue(v.Field(i)))
		}
		return out
	default:
		return v
	}
}

func (m *JobManager) Step(id, name, status, detail string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok || job.Status != "running" {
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
	if job, ok := m.jobs[id]; ok && job.Status == "running" {
		job.Result = result
	}
}

func (m *JobManager) Finish(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	job, ok := m.jobs[id]
	if !ok || job.Status != "running" {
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
