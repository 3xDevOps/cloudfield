import sys
n=sys.argv[1]
M={
'1':('internal/sshd/cost.go','return g.RunController.ResumeSession(ctx, run, actor, opts)','opts.Elsewhere = false; return g.RunController.ResumeSession(ctx, run, actor, opts)'),
'2':('internal/workerlifecycle/save_linux.go','	return let, l.savePaused(ctx, run, p, work)','	if err = l.savePaused(ctx, run, p, work); err != nil {\n		return nil, errors.Join(err, let(context.WithoutCancel(ctx), true))\n	}\n	return let, nil'),
'2b':('internal/server/workers_leave_linux.go','time.Now().Before(until)','until.IsZero()'),
'3':('internal/scheduler/machine_loss.go','if transferErr != nil || t.Stage != store.TransferLeaving {','if transferErr != nil || t.Stage == "never" {'),
'5':('internal/server/workers_sessions_linux.go','if err == nil && t.Generation == req.GetGeneration() {','if err == nil && t.Generation == req.GetGeneration() || errors.Is(err, store.ErrNotFound) {'),
'6':('internal/gitengine/capture.go','[]byte(c.m.Carry)); err != nil {\n		return fail(err)','[]byte(c.m.Carry)); err != nil && false {\n		return fail(err)'),
'7':('internal/store/run_transfers_linux.go','if !keepPark {','if keepPark {'),
'7b':('internal/scheduler/machine_loss.go','park.Generation >= saved.Generation','park.Generation > 0'),
'8':('internal/gitengine/capture.go','if errors.Is(err, ErrRunMetadataNotFound) {\n		// A start','if false {\n		// A start'),
'9':('internal/scheduler/machine_loss.go','if errors.Is(err, fs.ErrNotExist) || errors.Is(err, artifact.ErrCorrupt) {\n		slog','if err != nil {\n		slog'),
'10':('internal/scheduler/machine_loss.go','if conversation != run.HarnessSessionID {','if false {'),
'15':('internal/sshd/handlers.go','!s.cfg.MachineReached(ctx, id)','false'),
}
p,a,b=M[n]
s=open(p).read(); assert s.count(a)==1,(n,s.count(a))
if n=='6':
    s=s.replace('writeDurable(filepath.Join(carryDir(c.archive, run.ID), carryLatest), []byte(c.m.Carry))','error(nil)'); open(p,'w').write(s)
else: open(p,'w').write(s.replace(a,b))
