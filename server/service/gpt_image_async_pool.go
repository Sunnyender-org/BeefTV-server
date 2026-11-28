package service

import (
	"os"
	"strconv"
	"sync"
)

const defaultGptImageAsyncPoolSize = 8

type GptImageAsyncPool struct {
	sem chan struct{}
}

var (
	gptImageAsyncPoolOnce     sync.Once
	gptImageAsyncPoolInstance *GptImageAsyncPool
)

func GetGptImageAsyncPool() *GptImageAsyncPool {
	gptImageAsyncPoolOnce.Do(func() {
		size := defaultGptImageAsyncPoolSize
		if raw := os.Getenv("GPT_IMAGE_ASYNC_POOL_SIZE"); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				size = parsed
			}
		}
		gptImageAsyncPoolInstance = &GptImageAsyncPool{
			sem: make(chan struct{}, size),
		}
	})
	return gptImageAsyncPoolInstance
}

func (p *GptImageAsyncPool) Submit(fn func()) bool {
	if p == nil || fn == nil {
		return false
	}
	select {
	case p.sem <- struct{}{}:
		go func() {
			defer func() { <-p.sem }()
			fn()
		}()
		return true
	default:
		return false
	}
}
