package server

import (
	"testing"
	"time"

	"github.com/firecracker-microvm/firecracker-go-sdk"
	"github.com/firecracker-microvm/firecracker-go-sdk/client/models"
	"github.com/stretchr/testify/assert"
)

func TestDefaultConfig(t *testing.T) {
	config := DefaultConfig()

	assert.Equal(t, "127.0.0.1:8080", config.BindAddress)
	assert.Equal(t, "127.0.0.1:8081", config.Metrics.Address)
}

func TestNewConfig(t *testing.T) {
	config, err := NewConfig("testdata/config1.yaml")
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}

	assert.Equal(t, "testdata/config1.yaml", config.path)
}

func TestNewConfigNetworkInterface(t *testing.T) {
	config, err := NewConfig("testdata/config1.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	networkInterface := config.Pools[0].Firecracker.NetworkInterface
	if networkInterface == nil {
		t.Fatal("expected network interface configuration to be set")
	}

	assert.Equal(t, &FirecrackerTokenBucketConfig{
		Size: 131072000, RefillTime: 1000, OneTimeBurst: firecracker.Int64(262144000),
	}, networkInterface.InRateLimiter.Bandwidth)
	assert.Equal(t, &FirecrackerTokenBucketConfig{
		Size: 10000, RefillTime: 1000,
	}, networkInterface.InRateLimiter.Ops)
	assert.Equal(t, &FirecrackerTokenBucketConfig{
		Size: 26214400, RefillTime: 1000,
	}, networkInterface.OutRateLimiter.Bandwidth)
	assert.Nil(t, networkInterface.OutRateLimiter.Ops)

	// A pool without a network_interface block leaves the interface unlimited.
	assert.Nil(t, config.Pools[1].Firecracker.NetworkInterface)
}

func TestNewConfigNetworkInterfaceInvalid(t *testing.T) {
	// A token bucket without a size is rejected.
	_, err := NewConfig("testdata/config2.yaml")
	assert.ErrorContains(t, err, "Config.Pools[0].Firecracker.NetworkInterface.InRateLimiter.Bandwidth.Size")
}

func TestNewConfigRootfs(t *testing.T) {
	config, err := NewConfig("testdata/config1.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	rootfs := config.Pools[0].Firecracker.Rootfs
	if rootfs == nil {
		t.Fatal("expected rootfs configuration to be set")
	}

	assert.Equal(t, &FirecrackerTokenBucketConfig{
		Size: 52428800, RefillTime: 1000,
	}, rootfs.RateLimiter.Bandwidth)
	assert.Equal(t, &FirecrackerTokenBucketConfig{
		Size: 2000, RefillTime: 1000,
	}, rootfs.RateLimiter.Ops)

	// A pool without a rootfs block leaves the block device unlimited.
	assert.Nil(t, config.Pools[1].Firecracker.Rootfs)
}

func TestNewConfigRootfsInvalid(t *testing.T) {
	// A token bucket without a refill time is rejected.
	_, err := NewConfig("testdata/config3.yaml")
	assert.ErrorContains(t, err, "Config.Pools[0].Firecracker.Rootfs.RateLimiter.Ops.RefillTime")
}

func TestFirecrackerRateLimiterConfigToSDK(t *testing.T) {
	var nilRateLimiter *FirecrackerRateLimiterConfig
	assert.Nil(t, nilRateLimiter.toSDK())

	rateLimiter := &FirecrackerRateLimiterConfig{
		Bandwidth: &FirecrackerTokenBucketConfig{Size: 131072000, RefillTime: 1000, OneTimeBurst: firecracker.Int64(262144000)},
	}

	assert.Equal(t, &models.RateLimiter{
		Bandwidth: &models.TokenBucket{
			Size:         firecracker.Int64(131072000),
			RefillTime:   firecracker.Int64(1000),
			OneTimeBurst: firecracker.Int64(262144000),
		},
	}, rateLimiter.toSDK())
}

func TestNewConfigPoolLimits(t *testing.T) {
	config, err := NewConfig("testdata/config4.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assert.Equal(t, 24*time.Hour, config.Pools[0].MaxLifetime)
	assert.Equal(t, int64(64), config.Pools[0].MaxLogSizeMib)

	// A pool without limits leaves the VM lifetime and console log unbounded.
	assert.Equal(t, time.Duration(0), config.Pools[1].MaxLifetime)
	assert.Equal(t, int64(0), config.Pools[1].MaxLogSizeMib)
}

func TestNewConfigPoolLimitsInvalid(t *testing.T) {
	// A negative lifetime is rejected.
	_, err := NewConfig("testdata/config5.yaml")
	assert.ErrorContains(t, err, "Config.Pools[0].MaxLifetime")
}

func TestNewConfigRepository(t *testing.T) {
	config, err := NewConfig("testdata/config6.yaml")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	assert.Equal(t, "octocat/hello-world", config.Pools[0].Runner.Repository)
	assert.Empty(t, config.Pools[0].Runner.Organization)
	assert.Equal(t, int64(1), config.Pools[0].Runner.GroupID)
}

func TestNewConfigRepositoryInvalid(t *testing.T) {
	// A pool must set exactly one of organization and repository, and the
	// repository must be in owner/repo format.
	_, err := NewConfig("testdata/config7.yaml")
	assert.ErrorContains(t, err, "Config.Pools[0].Runner.Organization")
	assert.ErrorContains(t, err, "Config.Pools[1].Runner.Organization")
	assert.ErrorContains(t, err, "Config.Pools[2].Runner.Repository")
	assert.ErrorContains(t, err, "Config.Pools[3].Runner.Repository")
	assert.ErrorContains(t, err, "Config.Pools[4].Runner.Repository")
}
