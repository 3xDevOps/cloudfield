package runtime

import "testing"

func TestOfflineSpecHasNoNetwork(t *testing.T) {
	d := &Docker{namePrefix: defaultNamePrefix, networkMode: "cloudfield-agents"}
	spec := validSpec()
	spec.Offline = true
	_, hostCfg := d.containerConfig(spec, "")
	if hostCfg.NetworkMode != "none" {
		t.Errorf("NetworkMode = %q, want none", hostCfg.NetworkMode)
	}
	spec.Offline = false
	if _, hostCfg = d.containerConfig(spec, ""); hostCfg.NetworkMode != "cloudfield-agents" {
		t.Errorf("without Offline NetworkMode = %q, want the agent network", hostCfg.NetworkMode)
	}
	spec.Offline, spec.Egress = true, true
	if err := spec.Validate(); err == nil {
		t.Error("Validate accepted a spec both offline and on the egress network")
	}
}
