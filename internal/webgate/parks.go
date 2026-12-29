package webgate

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// ParkBackend is a Backend that streams a session's parked checkout.
type ParkBackend interface {
	ParkExport(context.Context, protocol.ParkExportRequest) (io.ReadCloser, protocol.ParkExport, error)
}

// handleParkExport answers a form POST with one parked checkout as a raw
// disk image, for the browser to save. The server decides who may read it.
// A stream that ends short aborts the response, so the browser reports a
// failed download and keeps no partial image as a whole one.
func (g *Gateway) handleParkExport(w http.ResponseWriter, form *http.Request) {
	r, ok := formRequest(w, form, "parked checkout export")
	if !ok {
		return
	}
	backend, ok := g.Authorize(w, r, false)
	if !ok {
		return
	}
	parks, ok := backend.(ParkBackend)
	if !ok {
		WriteError(w, http.StatusNotFound, &protocol.Error{Code: protocol.CodeMethodNotFound, Message: "this gateway does not export parked checkouts"})
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stopGateway := context.AfterFunc(g.ctx, cancel)
	defer stopGateway()
	req := protocol.ParkExportRequest{RunID: r.PathValue("run"), ParkRef: protocol.ParkRef{Checkout: r.PathValue("checkout"), Manifest: r.PathValue("manifest")}}
	source, meta, err := parks.ParkExport(ctx, req)
	if err != nil {
		perr := developmentError(err)
		WriteError(w, StatusFor(perr.Code), perr)
		return
	}
	defer func() { _ = source.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = source.Close() })
	defer stop()
	if meta.Size <= 0 {
		WriteError(w, http.StatusBadGateway, &protocol.Error{Code: protocol.CodeInternal, Message: "parked checkout export has no size"})
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	w.Header().Set("Content-Disposition", `attachment; filename="parked-checkout-`+safeFilenamePart(req.Checkout)+`.raw"`)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox")
	controller := http.NewResponseController(w)
	defer func() { _ = controller.SetWriteDeadline(time.Time{}) }()
	// The server sends nothing while it rebuilds and checks the image.
	_ = controller.Flush()
	buf := make([]byte, 256<<10)
	for remaining := meta.Size; remaining > 0; {
		want := int(min(int64(len(buf)), remaining))
		if _, err = io.ReadFull(source, buf[:want]); err != nil || ctx.Err() != nil {
			panic(http.ErrAbortHandler)
		}
		_ = controller.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
		if _, err = w.Write(buf[:want]); err != nil {
			return
		}
		remaining -= int64(want)
	}
}
