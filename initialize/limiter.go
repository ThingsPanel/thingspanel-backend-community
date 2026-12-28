package initialize

import (
	"sync"

	"golang.org/x/time/rate"
)

type DeviceAuthLimiter struct {
	mu       sync.Mutex
	limiters map[string]*rate.Limiter
}

var daLimiter *DeviceAuthLimiter

func NewDeviceAuthLimiter() *DeviceAuthLimiter {
	if daLimiter == nil {
		daLimiter = &DeviceAuthLimiter{
			limiters: make(map[string]*rate.Limiter),
		}
	}
	return daLimiter
}

func (dal *DeviceAuthLimiter) GetLimiter(key string) *rate.Limiter {
	dal.mu.Lock()
	defer dal.mu.Unlock()

	limiter, ok := dal.limiters[key]
	if !ok {
		limiter = rate.NewLimiter(rate.Limit(1.0/3.0), 1) // 每3秒1个请求，突发容量为1
		dal.limiters[key] = limiter
	}
	return limiter
}

func (dal *DeviceAuthLimiter) Allow(key string) bool {
	limiter := dal.GetLimiter(key)
	return limiter.Allow()
}
