package algorithm

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	sdk "project/pkg/algorithmsdk"
)

// Only a platform operator can select this local worker. Tenant requests
// contain numeric samples only, never a URL, process name or model path.
func init() {
	path := os.Getenv("TP_SKTIME_SOCKET")
	if !filepath.IsAbs(path) {
		return
	}
	err := sdk.Register(Algorithm{ID: "sktime-drift", Name: "sktime 漂移预测", Description: "根据窗口首末值的平均变化预测下一次读数，适用于等间隔采样。", Version: "1.0.0"}, localForecast(path))
	if err != nil {
		panic(err)
	}
}

func localForecast(path string) sdk.Calculator {
	slots := make(chan struct{}, 4)
	return func(xs []float64) (float64, error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			return 0, errors.New("本机算法服务繁忙")
		}
		deadline := time.Now().Add(150 * time.Millisecond)
		conn, err := net.DialTimeout("unix", path, 50*time.Millisecond)
		unavailable := errors.New("本机算法服务不可用或超时")
		if err != nil {
			return 0, unavailable
		}
		defer conn.Close()
		if conn.SetDeadline(deadline) != nil || json.NewEncoder(conn).Encode(map[string]any{"samples": xs}) != nil {
			return 0, unavailable
		}
		var result struct {
			Value *float64 `json:"value"`
		}
		if json.NewDecoder(io.LimitReader(conn, 512)).Decode(&result) != nil || result.Value == nil {
			return 0, unavailable
		}
		return *result.Value, nil
	}
}
