package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/cloudfield-ai/cloudfield/internal/guest/guestpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type memoryGrowth struct {
	mu      sync.Mutex
	ceiling uint64
	// Keep all the headroom the kernel, helper and git had at boot.
	reserve  uint64
	meminfo  string
	previous uint64
	// A write can take effect even if reading its result fails. Never
	// lower the limit to roll it back under a running command.
	pending uint64
}

func (s *service) SessionMemory(ctx context.Context, req *guestpb.SessionMemoryRequest) (*guestpb.SessionMemoryReply, error) {
	c := s.cgroup
	if c == nil || c.growth == nil || s.bootError != "" {
		return nil, status.Error(codes.FailedPrecondition, "session memory growth requires a successful boot with a memory ceiling")
	}
	g := c.growth
	from, target := req.GetFromBytes(), req.GetTargetBytes()
	if from != 0 || target != 0 {
		if from == 0 || target <= from || target%(1<<20) != 0 {
			return nil, status.Error(codes.InvalidArgument, "session memory can only increase to a whole number of MiB")
		}
		if target > g.ceiling {
			return nil, status.Errorf(codes.FailedPrecondition, "session memory target %d exceeds the boot ceiling %d", target, g.ceiling)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	path := filepath.Join(c.dir, "memory.max")
	current, err := c.readSessionMemory(path)
	if err != nil || target == 0 {
		return current, err
	}
	if current.LimitBytes == target && g.previous == from {
		return current, nil
	}
	if current.LimitBytes != from {
		return nil, status.Errorf(codes.FailedPrecondition, "session memory limit is %d bytes, expected %d", current.LimitBytes, from)
	}
	if current.OnlineBytes-g.reserve < target {
		return nil, status.Errorf(codes.FailedPrecondition, "session memory needs %d bytes plus %d reserved, only %d online", target, g.reserve, current.OnlineBytes)
	}
	if err = ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	g.pending = target
	writeErr := os.WriteFile(path, []byte(strconv.FormatUint(target, 10)), 0)
	after, err := c.readSessionMemory(path)
	if writeErr != nil {
		return nil, status.Errorf(codes.Internal, "raise session memory.max to %d: %v", target, errors.Join(writeErr, err))
	}
	if err != nil {
		return nil, err
	}
	if after.LimitBytes != target {
		return nil, status.Errorf(codes.Internal, "session memory.max reads %d bytes after writing %d", after.LimitBytes, target)
	}
	return after, nil
}

// readSessionMemory accepts only the last verified limit or the result of
// the host's pending write. The caller holds growth.mu.
func (c *sessionCgroup) readSessionMemory(path string) (*guestpb.SessionMemoryReply, error) {
	g := c.growth
	meminfo, err := readCounters(g.meminfo, 1024)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read guest memory: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read session memory.max: %v", err)
	}
	limit, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "parse session memory.max: %v", err)
	}
	online := meminfo["MemTotal"]
	if online < limit || online-limit < g.reserve {
		return nil, status.Errorf(codes.FailedPrecondition, "guest MemTotal %d bytes cannot cover session memory.max %d plus %d reserved", online, limit, g.reserve)
	}
	if previous := c.memoryMax.Load(); limit != previous {
		if limit == 0 || limit != g.pending {
			return nil, status.Errorf(codes.FailedPrecondition, "session memory.max changed from %d to %d outside the helper", previous, limit)
		}
		g.previous = previous
		c.memoryMax.Store(limit)
	}
	g.pending = 0
	return &guestpb.SessionMemoryReply{LimitBytes: limit, OnlineBytes: online}, nil
}
