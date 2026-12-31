package linkwire

import (
	"bufio"
	"encoding/json"
	"io"
	"sync/atomic"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/workerrelease"
)

// An export rides one guest stream whose payload is an ExportAsk of at
// most ExportMaxAsk bytes. The worker answers an ExportHeader of at most
// ExportMaxHeader bytes behind its length as four bytes, big-endian, or
// ends the stream, which is its refusal. The controller answers lines,
// each an ExportLine of at most ExportMaxLine bytes: Body asks for the
// bytes of the state disk and then of the checkout, and OK or Error ends
// the export. The worker answers an OK with the one byte ExportEnded.
//
// With Copy the controller asks with Copy and sends a one-use rendezvous
// per image. The final OK still follows the normal durable receipt.
//
// Where the header's Blocks is artifact.BlockSize, the controller may ask
// with a line with Blocks in place of Body. Have digests of 32 bytes follow
// that line, those of the blocks it keeps of the state disk, in order and
// all zero for one it lacks, and the worker answers with SendBlocks of the
// state disk and then, where there is one, of the checkout. If both the
// header and the Blocks line set Batches, the controller sends exportNext
// between consecutive batches of checkoutBatch checkout blocks. Only the
// final OK says the export was kept.
const (
	ExportMaxAsk    = 512
	ExportMaxHeader = 4096
	ExportMaxLine   = 1024
	// ExportMaxState and ExportMaxCheckout bound the image a header may
	// name of each disk, by the size the engine makes that disk at:
	// stateDiskBytes in internal/runtime/vm, and vmCheckoutDiskBytes in
	// internal/gitengine, which a flattened checkout has in full.
	ExportMaxState    = 1 << 30
	ExportMaxCheckout = 128 << 30
	ExportEnded       = 0x06
	exportNext        = 0x05

	// A hole takes one byte on the wire but the controller hashes all
	// 4 MiB. Limit the worker's lead to 1 GiB of logical data so a write
	// behind a long run of holes need not wait for the whole run.
	checkoutBatch = 256
	ExportMaxNext = (ExportMaxCheckout/artifact.BlockSize - 1) / checkoutBatch
)

// ExportBudgets bounds the waits of one export. Header is how long the
// controller waits for the worker's header, which the worker writes only
// once it has flattened the checkout and read every byte of both images
// for their digests. Idle is how long either end waits for the other
// while header, request and bytes are exchanged. Answer is how long the
// worker waits, once it sent its last byte, for the controller to store
// and check what it received.
type ExportBudgets struct{ Header, Idle, Answer time.Duration }

// ExportAsk names the one VM a controller asks a worker to read. Export
// is 1. It names no team: the worker has that from its own link.
type ExportAsk struct {
	Export     int    `json:"export"`
	Run        string `json:"run"`
	Generation int64  `json:"generation"`
	Create     string `json:"create"`
	Epoch      int64  `json:"epoch"`
	Kind       int    `json:"kind"`
	Finish     uint64 `json:"finish,omitempty"`
}

// ExportHeader is what the worker read of the VM, before its bytes.
type ExportHeader struct {
	Kind           int                     `json:"kind"`
	Inventory      workerrelease.Inventory `json:"inventory"`
	Instance       string                  `json:"instance"`
	Clean          bool                    `json:"clean"`
	StateName      string                  `json:"state_name"`
	StateTarget    string                  `json:"state_target"`
	Size           int64                   `json:"size"`
	CheckoutSize   int64                   `json:"checkout_size"`
	CheckoutDigest artifact.Digest         `json:"checkout_digest"`
	// Blocks is the size of the blocks the worker can send the disks in, 0
	// where it sends them whole.
	Copy    bool  `json:"copy,omitempty"`
	Blocks  int64 `json:"blocks,omitempty"`
	Batches bool  `json:"batches,omitempty"`
}

// ExportLine is one answer of the controller.
type ExportLine struct {
	Copy    bool   `json:"copy,omitempty"`
	Body    bool   `json:"body,omitempty"`
	Blocks  bool   `json:"blocks,omitempty"`
	Batches bool   `json:"batches,omitempty"`
	Have    int    `json:"have,omitempty"`
	OK      bool   `json:"ok,omitempty"`
	Error   string `json:"error,omitempty"`
}

// WriteExportLine writes line as ReadExportLine reads it.
func WriteExportLine(w io.Writer, line ExportLine) error {
	raw, err := json.Marshal(line)
	if err == nil {
		_, err = w.Write(append(raw, '\n'))
	}
	return err
}

// ReadExportLine reads one line of the controller.
func ReadExportLine(r *bufio.Reader) (ExportLine, error) {
	raw, err := r.ReadBytes('\n')
	if err != nil {
		return ExportLine{}, err
	}
	var line ExportLine
	return line, json.Unmarshal(raw, &line)
}

// Idle is a stream that ends once a read or a write on it waited for the
// peer longer than the bound it was last given: neither end is left
// waiting on a peer that stopped. Time an end spends on its own work,
// between two calls, is not counted.
type Idle struct {
	ch    io.ReadWriteCloser
	wait  atomic.Int64
	timer *time.Timer
}

// NewIdle bounds each read and write on ch by wait. Its user calls Stop
// once it is done with the stream.
func NewIdle(ch io.ReadWriteCloser, wait time.Duration) *Idle {
	i := &Idle{ch: ch, timer: time.AfterFunc(time.Hour, func() { _ = ch.Close() })}
	i.timer.Stop()
	i.wait.Store(int64(wait))
	return i
}

// Bound sets how long the next reads and writes may wait.
func (i *Idle) Bound(wait time.Duration) { i.wait.Store(int64(wait)) }

// Stop ends the watch of the stream, which it leaves open.
func (i *Idle) Stop() { i.timer.Stop() }

func (i *Idle) Read(p []byte) (int, error) {
	i.timer.Reset(time.Duration(i.wait.Load()))
	n, err := i.ch.Read(p)
	i.timer.Stop()
	return n, err
}

func (i *Idle) Write(p []byte) (int, error) {
	i.timer.Reset(time.Duration(i.wait.Load()))
	n, err := i.ch.Write(p)
	i.timer.Stop()
	return n, err
}
