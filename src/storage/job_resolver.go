package storage

import (
	"io"
	"sync"
	"time"

	"github.com/elliotchance/orderedmap"
	"github.com/google/uuid"
	"github.com/pkg/errors"
)

func newJobResolver() *JobResolver {
	return &JobResolver{
		appIdToSignJobMap:   orderedmap.NewOrderedMap(),
		idToReturnJobMap:    map[string]*ReturnJob{},
		appIdToReturnJobMap: map[string]*ReturnJob{},
	}
}

type JobResolver struct {
	mu                  sync.Mutex
	appIdToSignJobMap   *orderedmap.OrderedMap
	idToReturnJobMap    map[string]*ReturnJob
	appIdToReturnJobMap map[string]*ReturnJob
}

// MakeSignJob keeps at most one pending request per app.
func (r *JobResolver) MakeSignJob(appId string, profileId string) {
	r.mu.Lock()
	r.appIdToSignJobMap.Set(appId, &signJob{
		ts:        time.Now(),
		appId:     appId,
		profileId: profileId,
	})
	r.mu.Unlock()
	Changes.notify()
}

var ErrNotFound = errors.New("not found")

// ClaimLastJob publishes the job for 2FA. The caller owns cleanup until
// it hands the job off to an external builder.
func (r *JobResolver) ClaimLastJob() (*ReturnJob, error) {
	r.mu.Lock()
	if r.appIdToSignJobMap.Len() < 1 {
		r.mu.Unlock()
		return nil, errors.WithMessage(ErrNotFound, "sign job")
	}

	elem := r.appIdToSignJobMap.Back()
	r.appIdToSignJobMap.Delete(elem.Key)
	job := elem.Value.(*signJob)
	returnJob := &ReturnJob{
		Id:        uuid.NewString(),
		Ts:        time.Now(),
		AppId:     job.appId,
		profileId: job.profileId,
		codes:     make(chan string, 1),
	}
	r.idToReturnJobMap[returnJob.Id] = returnJob
	r.appIdToReturnJobMap[job.appId] = returnJob
	r.mu.Unlock()
	Changes.notify()

	return returnJob, nil
}

func (r *JobResolver) TakeLastJob(writer io.Writer) error {
	job, err := r.ClaimLastJob()
	if err != nil {
		return err
	}
	if err := job.writeArchive(writer); err != nil {
		r.DeleteById(job.Id)
		return errors.WithMessage(err, "write archive")
	}
	return nil
}

func (r *JobResolver) Cleanup(timeout time.Duration) {
	r.mu.Lock()
	removed := false
	defer func() {
		r.mu.Unlock()
		if removed {
			Changes.notify()
		}
	}()
	now := time.Now()
	var deleteList []any
	for el := r.appIdToSignJobMap.Front(); el != nil; el = el.Next() {
		job := el.Value.(*signJob)
		if now.After(job.ts.Add(timeout)) {
			deleteList = append(deleteList, el.Key)
		}
	}
	for _, key := range deleteList {
		r.appIdToSignJobMap.Delete(key)
		removed = true
	}
	var deleteList2 []string
	for id, job := range r.idToReturnJobMap {
		if now.After(job.Ts.Add(timeout)) {
			deleteList2 = append(deleteList2, id)
		}
	}
	for _, id := range deleteList2 {
		if r.deleteById(id) {
			removed = true
		}
	}
}

func (r *JobResolver) GetStatusByAppId(id string) (bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, jobPending := r.appIdToSignJobMap.Get(id)
	_, jobExists := r.appIdToReturnJobMap[id]
	return jobPending, jobExists
}

func (r *JobResolver) GetById(id string) (*ReturnJob, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.idToReturnJobMap[id]
	return job, ok
}

func (r *JobResolver) GetByAppId(id string) (*ReturnJob, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	job, ok := r.appIdToReturnJobMap[id]
	return job, ok
}

func (r *JobResolver) DeleteById(id string) bool {
	r.mu.Lock()
	ok := r.deleteById(id)
	r.mu.Unlock()
	if ok {
		Changes.notify()
	}
	return ok
}

func (r *JobResolver) deleteById(id string) bool {
	job, ok := r.idToReturnJobMap[id]
	if !ok {
		return false
	}
	if r.appIdToReturnJobMap[job.AppId] == job {
		delete(r.appIdToReturnJobMap, job.AppId)
	}
	delete(r.idToReturnJobMap, id)
	return true
}
