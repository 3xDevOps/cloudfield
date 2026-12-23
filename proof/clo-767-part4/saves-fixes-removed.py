import sys
n=sys.argv[1]
M={
'1':('internal/workerlifecycle/save_linux.go','last.Op == "resume" && last.Seq > held.Call','last.Op == "none" && last.Seq > held.Call'),
'3':('internal/gitengine/capture.go','	if len(leftOut) > 0 {\n		if err = writeDurable','	if len(leftOut) < 0 {\n		if err = writeDurable'),
'4':('internal/store/state_points_linux.go','run_id = ? AND kept = 0 AND rowid','run_id = ? AND rowid'),
'4b':('internal/workerrecovery/restore_linux.go','if saved != (artifact.Digest{}) {','if saved == (artifact.Digest{1}) {'),
'8':('internal/server/workers_machines_linux.go','if h.Mode != off && h.Mode != domain.HostJoined {','if h.Mode != off {'),
}
p,a,b=M[n]
s=open(p).read(); assert s.count(a)==1,(n,s.count(a)); open(p,'w').write(s.replace(a,b))
