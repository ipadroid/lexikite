package main

// 媒体生成优先级队列（纯逻辑，无自身 mutex，由 mediaService.mu 保护）。
// 交互优先于后台消费；同一优先级内 FIFO。队列只保存待生成任务，
// 正在 generating 的任务由 mediaService.pendingJobs 保留（worker pop 后仍在册）。

type mediaPriority uint8

const (
	mediaInteractive mediaPriority = iota
	mediaBackground
)

// 容量：总计 256 与旧 chan 容量一致；后台严格小于交互预留（32 < 224），
// 保证后台塞满时用户点播仍有空位。
const (
	mediaInteractiveQueueCapacity = 224
	mediaBackgroundQueueCapacity  = 32
)

type mediaJob struct {
	id       string
	owner    string
	priority mediaPriority
}

type priorityMediaQueue struct {
	interactive []mediaJob
	background  []mediaJob
	wake        chan struct{}
}

func newPriorityMediaQueue() *priorityMediaQueue {
	return &priorityMediaQueue{wake: make(chan struct{}, 1)}
}

func (q *priorityMediaQueue) notify() {
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

func (q *priorityMediaQueue) len() int            { return len(q.interactive) + len(q.background) }
func (q *priorityMediaQueue) interactiveLen() int { return len(q.interactive) }
func (q *priorityMediaQueue) backgroundLen() int  { return len(q.background) }

func (q *priorityMediaQueue) enqueue(j mediaJob) bool {
	if j.priority == mediaBackground {
		if len(q.background) >= mediaBackgroundQueueCapacity {
			return false
		}
		q.background = append(q.background, j)
	} else {
		if len(q.interactive) >= mediaInteractiveQueueCapacity {
			return false
		}
		q.interactive = append(q.interactive, j)
	}
	q.notify()
	return true
}

// promote 将后台待生成任务提升为交互优先级（不产生重复任务）。
// 已在交互队列（或已离开队列进入 generating，调用方以 pendingJobs 判定）时返回 false。
func (q *priorityMediaQueue) promote(id string) bool {
	if len(q.interactive) >= mediaInteractiveQueueCapacity {
		return false
	}
	for i, j := range q.background {
		if j.id == id {
			q.background = append(q.background[:i], q.background[i+1:]...)
			j.priority = mediaInteractive
			q.interactive = append(q.interactive, j)
			q.notify()
			return true
		}
	}
	return false
}

func (q *priorityMediaQueue) pop() (mediaJob, bool) {
	var jobs *[]mediaJob
	if len(q.interactive) > 0 {
		jobs = &q.interactive
	} else if len(q.background) > 0 {
		jobs = &q.background
	} else {
		return mediaJob{}, false
	}
	j := (*jobs)[0]
	(*jobs)[0] = mediaJob{}
	*jobs = (*jobs)[1:]
	if len(q.interactive)+len(q.background) > 0 {
		q.notify()
	}
	return j, true
}
