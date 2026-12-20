// Copyright 2026 Cheetah Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package session

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type triggerWindow struct {
	requests uint
	end      time.Time
}

type triggerRate struct {
	mu        sync.Mutex
	limit     uint
	windows   map[int64]triggerWindow
	nextSweep time.Time
}

// ScopedAgentTriggerLimit shares a per-token one-minute window between create
// and restart on this router. It does not rate-limit personal authentication.
func ScopedAgentTriggerLimit(limit uint) gin.HandlerFunc {
	rate := triggerRate{limit: limit}
	return func(c *gin.Context) {
		if agent := ScopedAgent(c); agent != nil {
			if retry := rate.take(agent.ID, time.Now()); retry > 0 {
				seconds := (retry + time.Second - 1) / time.Second
				c.Header("Retry-After", strconv.FormatInt(int64(seconds), 10))
				c.AbortWithStatus(http.StatusTooManyRequests)
				return
			}
		}
		c.Next()
	}
}

func (r *triggerRate) take(id int64, now time.Time) time.Duration {
	if r.limit == 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.windows == nil {
		r.windows = make(map[int64]triggerWindow)
	}
	if !now.Before(r.nextSweep) {
		for id, window := range r.windows {
			if !now.Before(window.end) {
				delete(r.windows, id)
			}
		}
		r.nextSweep = now.Add(time.Minute)
	}
	window := r.windows[id]
	if !now.Before(window.end) {
		window = triggerWindow{end: now.Add(time.Minute)}
	}
	if window.requests >= r.limit {
		return window.end.Sub(now)
	}
	window.requests++
	r.windows[id] = window
	return 0
}
