package delivery

import (
	"fmt"
	"math/rand"
	"sync"
	"time"
)

// MockPlatform 是 Platform 的本地开发实现。
// 每个 task 维护一份内存状态，累计消耗只增不减；交互数据由累计消耗按固定比例推导。
// 注意：它不感知任务预算上限，"不超过剩余预算" 由调用方（handler）负责 clamp。
type MockPlatform struct {
	mu       sync.Mutex
	rng      *rand.Rand
	state    map[string]mockState
	maxStep  int64
	failRate float64
	clock    func() time.Time
}

type mockState struct {
	spend    int64
	imprRate int64 // 每 100 金额产生的曝光数
	ctrBp    int64 // 每 10000 次曝光的点击数
	likeBp   int64 // 每 10000 次点击的点赞数
	cmtBp    int64 // 每 10000 次点击的评论数
}

type MockOptions struct {
	Seed     int64
	MaxStep  int64
	FailRate float64
	Clock    func() time.Time
}

func NewMockPlatform(opts MockOptions) *MockPlatform {
	if opts.MaxStep <= 0 {
		opts.MaxStep = 10_000
	}
	if opts.Seed == 0 {
		opts.Seed = time.Now().UnixNano()
	}
	if opts.Clock == nil {
		opts.Clock = time.Now
	}
	return &MockPlatform{
		rng:      rand.New(rand.NewSource(opts.Seed)),
		state:    make(map[string]mockState),
		maxStep:  opts.MaxStep,
		failRate: opts.FailRate,
		clock:    opts.Clock,
	}
}

func (m *MockPlatform) FetchMetrics(taskID string) (Metrics, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.failRate > 0 && m.rng.Float64() < m.failRate {
		return Metrics{}, fmt.Errorf("mock platform: fetch metrics for task %s failed", taskID)
	}

	st, ok := m.state[taskID]
	if !ok {
		st = mockState{
			imprRate: 700 + m.rng.Int63n(601),  // 7 ~ 13 曝光/金额
			ctrBp:    200 + m.rng.Int63n(601),  // 2% ~ 8% 点击率
			likeBp:   500 + m.rng.Int63n(1001), // 5% ~ 15% 点赞率
			cmtBp:    500 + m.rng.Int63n(1501), // 5% ~ 20% 评论率
		}
	}
	st.spend += m.rng.Int63n(m.maxStep + 1)
	m.state[taskID] = st

	impressions := st.spend * st.imprRate / 100
	clicks := impressions * st.ctrBp / 10_000
	likes := clicks * st.likeBp / 10_000
	comments := clicks * st.cmtBp / 10_000

	return Metrics{
		Spend:       st.spend,
		Impressions: impressions,
		Clicks:      clicks,
		Likes:       likes,
		Comments:    comments,
		ReportedAt:  m.clock(),
	}, nil
}
