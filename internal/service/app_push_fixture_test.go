package service

import (
	"context"
	"io"
	"net"
	"os/exec"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func startAppPushTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	binary, err := exec.LookPath("redis-server")
	if err != nil {
		t.Skip("redis-server unavailable for isolated app push test")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal("reserve isolated Redis port")
	}
	address := listener.Addr().String()
	_, portText, _ := net.SplitHostPort(address)
	_ = listener.Close()
	command := exec.Command(binary, "--bind", "127.0.0.1", "--port", portText, "--protected-mode", "no", "--save", "", "--appendonly", "no")
	command.Stdout, command.Stderr = io.Discard, io.Discard
	if err := command.Start(); err != nil {
		t.Fatal("start isolated Redis fixture")
	}
	client := redis.NewClient(&redis.Options{Addr: address, MaxRetries: 0, DialTimeout: 100 * time.Millisecond})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if client.Ping(context.Background()).Err() == nil {
			t.Cleanup(func() { _ = command.Process.Kill(); _ = command.Wait() })
			return client
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = command.Process.Kill()
	_ = command.Wait()
	_ = client.Close()
	t.Fatal("isolated Redis fixture did not become ready")
	return nil
}
