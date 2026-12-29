package main

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestFilesCatPreservesBytes(t *testing.T) {
	data := []byte{0xff, 0, 0x80, 'A'}
	fakeLinkedServer(t, map[string]*fakeReply{
		protocol.MethodWorkspaceList: {result: protocol.WorkspaceListResult{Workspaces: []protocol.Workspace{{ID: "ws1", Name: "app"}}}},
		protocol.MethodFilesRead:     {result: protocol.FilesReadResult{Content: string(data), Binary: true}},
		protocol.MethodFilesDownload: {result: protocol.FilesDownloadResult{Content: data, Size: int64(len(data))}},
	})
	got, err := captureStdout(t, func() error { return runFiles([]string{"cat", "app", "sample.bin"}) })
	if err != nil || got != string(data) {
		t.Fatalf("files cat = %x, %v; want %x", got, err, data)
	}
}
