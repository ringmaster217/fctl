package spec

import (
	"go.yaml.in/yaml/v3"

	"github.com/ringmaster217/fctl/pkg/diag"
)

// bodyPos is where the Markdown body of a frontmatter file starts.
func bodyPos(doc *Document) diag.Pos {
	return diag.Pos{File: doc.Path, Line: doc.BodyLine, Column: 1}
}

func decWorker(d *decoder, doc *Document) *Worker {
	o := d.object(doc.Root, "")
	w := &Worker{Name: doc.Name, Path: doc.Path, Pos: o.pos(), Body: doc.Body, BodyPos: bodyPos(doc)}
	w.Extends = field(o, "extends", decString)
	w.Params = field(o, "params", mapOf(decPromptParam))
	w.Description = field(o, "description", decString)
	w.WorkerRole = field(o, "workerRole", decString)
	w.SpawnableBy = field(o, "spawnableBy", decStrings)
	w.Model = field(o, "model", decString)
	w.Harness = field(o, "harness", decHarness(HarnessOverride))
	w.Runner = field(o, "runner", decString)
	w.Secrets = field(o, "secrets", decStrings)
	w.MCPServers = field(o, "mcpServers", decMCPServers)
	w.RequiredRepos = field(o, "requiredRepos", listOf(decRepoRef))
	w.Hooks = field(o, "hooks", listOf(decHookSource))
	w.NetworkPolicy = field(o, "networkPolicy", decNetworkPolicy)
	w.Ext = o.ext()
	o.done()
	return w
}

func decAutomation(d *decoder, doc *Document) *Automation {
	o := d.object(doc.Root, "")
	a := &Automation{Name: doc.Name, Path: doc.Path, Pos: o.pos(), Body: doc.Body, BodyPos: bodyPos(doc)}
	a.DisplayName = field(o, "displayName", decString)
	a.Enabled = field(o, "enabled", decBool)
	a.Worker = field(o, "worker", decString)
	a.Stage = field(o, "stage", decString)
	a.Model = field(o, "model", decString)
	a.Harness = field(o, "harness", decHarness(HarnessOverride))
	a.Runner = field(o, "runner", decString)
	a.Secrets = field(o, "secrets", decStrings)
	a.MCPServers = field(o, "mcpServers", decMCPServers)
	a.RequiredRepos = field(o, "requiredRepos", listOf(decRepoRef))
	a.Triggers = field(o, "triggers", listOf(decTrigger))
	a.Ext = o.ext()
	o.done()
	return a
}

func decTrigger(d *decoder, n *yaml.Node, ptr string) Trigger {
	o := d.object(n, ptr)
	t := Trigger{Pos: o.pos()}
	t.Provider = field(o, "provider", decString)
	t.Event = field(o, "event", decString)
	t.Filter = field(o, "filter", decObjectValue)
	t.Schedule = field(o, "schedule", decSchedule)
	t.Ext = o.ext()
	o.done()
	return t
}

func decSchedule(d *decoder, n *yaml.Node, ptr string) Schedule {
	o := d.object(n, ptr)
	s := Schedule{Pos: o.pos()}
	s.Name = field(o, "name", decString)
	s.Cron = field(o, "cron", decString)
	s.Ext = o.ext()
	o.done()
	return s
}

func decRunner(d *decoder, doc *Document) *Runner {
	o := d.object(doc.Root, "")
	r := &Runner{Name: doc.Name, Path: doc.Path, Pos: o.pos()}
	r.Description = field(o, "description", decString)
	r.SetupCommands = field(o, "setupCommands", decStrings)
	r.InstanceShape = field(o, "instanceShape", decInstanceShape)
	r.Capabilities = field(o, "capabilities", decCapabilities)
	r.Platform = field(o, "platform", decPlatform)
	r.Ext = o.ext()
	o.done()
	return r
}

func decInstanceShape(d *decoder, n *yaml.Node, ptr string) InstanceShape {
	o := d.object(n, ptr)
	s := InstanceShape{Pos: o.pos()}
	s.VCPUs = field(o, "vcpus", decInt)
	s.MemoryGB = field(o, "memoryGb", decInt)
	s.Ext = o.ext()
	o.done()
	return s
}

func decCapabilities(d *decoder, n *yaml.Node, ptr string) Capabilities {
	o := d.object(n, ptr)
	c := Capabilities{Pos: o.pos()}
	c.ComputerUse = field(o, "computerUse", decBool)
	c.Ext = o.ext()
	o.done()
	return c
}

func decPlatform(d *decoder, n *yaml.Node, ptr string) Platform {
	o := d.object(n, ptr)
	p := Platform{Pos: o.pos()}
	p.OS = field(o, "os", decString)
	p.Arch = field(o, "arch", decString)
	p.Linux = field(o, "linux", decLinuxPlatform)
	p.Mac = field(o, "mac", decMacPlatform)
	p.Ext = o.ext()
	o.done()
	return p
}

func decLinuxPlatform(d *decoder, n *yaml.Node, ptr string) LinuxPlatform {
	o := d.object(n, ptr)
	l := LinuxPlatform{Pos: o.pos()}
	l.DockerImage = field(o, "dockerImage", decString)
	l.RegistryCredentialSecretName = field(o, "registryCredentialSecretName", decString)
	l.Ext = o.ext()
	o.done()
	return l
}

func decMacPlatform(d *decoder, n *yaml.Node, ptr string) MacPlatform {
	o := d.object(n, ptr)
	m := MacPlatform{Pos: o.pos()}
	m.Version = field(o, "version", decString)
	m.Ext = o.ext()
	o.done()
	return m
}

func decWebhook(d *decoder, doc *Document) *Webhook {
	o := d.object(doc.Root, "")
	w := &Webhook{Name: doc.Name, Path: doc.Path, Pos: o.pos()}
	w.AuthMode = field(o, "authMode", decString)
	w.SignatureScheme = field(o, "signatureScheme", decString)
	w.SecretName = field(o, "secretName", decString)
	w.DeliveryIDHeader = field(o, "deliveryIdHeader", decString)
	w.Enabled = field(o, "enabled", decBool)
	w.Ext = o.ext()
	o.done()
	return w
}

func decScorer(d *decoder, doc *Document) *Scorer {
	o := d.object(doc.Root, "")
	s := &Scorer{Slug: doc.Name, Path: doc.Path, Pos: o.pos(), Body: doc.Body, BodyPos: bodyPos(doc)}
	s.Name = field(o, "name", decString)
	s.Description = field(o, "description", decString)
	s.Workers = field(o, "workers", decStrings)
	s.Stages = field(o, "stages", decStrings)
	s.ScopeMode = field(o, "scopeMode", decString)
	s.Output = field(o, "output", decString)
	s.Labels = field(o, "labels", listOf(decLabel))
	s.PassingScore = field(o, "passingScore", decFloat)
	s.SamplingRate = field(o, "samplingRate", decFloat)
	s.Model = field(o, "model", decString)
	s.Runner = field(o, "runner", decString)
	s.Secrets = field(o, "secrets", decStrings)
	s.MCPServers = field(o, "mcpServers", decMCPServers)
	s.Ext = o.ext()
	o.done()
	return s
}

func decLabel(d *decoder, n *yaml.Node, ptr string) Label {
	o := d.object(n, ptr)
	l := Label{Pos: o.pos()}
	l.Value = field(o, "value", decString)
	l.Score = field(o, "score", decFloat)
	l.Description = field(o, "description", decString)
	l.Ext = o.ext()
	o.done()
	return l
}

func decSuite(d *decoder, doc *Document) *BenchmarkSuite {
	o := d.object(doc.Root, "")
	s := &BenchmarkSuite{Slug: doc.Name, Path: doc.Path, Pos: o.pos()}
	s.Name = field(o, "name", decString)
	s.Description = field(o, "description", decString)
	s.Worker = field(o, "worker", decString)
	s.Stage = field(o, "stage", decString)
	s.ScopeMode = field(o, "scopeMode", decString)
	s.CorrectnessScorer = field(o, "correctnessScorer", decCorrectnessScorer)
	s.Configurations = field(o, "configurations", listOf(decConfiguration))
	s.Tasks = field(o, "tasks", decStrings)
	s.Ext = o.ext()
	o.done()
	return s
}

func decCorrectnessScorer(d *decoder, n *yaml.Node, ptr string) CorrectnessScorer {
	o := d.object(n, ptr)
	c := CorrectnessScorer{Pos: o.pos()}
	c.Runner = field(o, "runner", decString)
	c.Model = field(o, "model", decString)
	c.Ext = o.ext()
	o.done()
	return c
}

func decConfiguration(d *decoder, n *yaml.Node, ptr string) Configuration {
	o := d.object(n, ptr)
	c := Configuration{Pos: o.pos()}
	c.Name = field(o, "name", decString)
	c.Workers = field(o, "workers", listOf(decWorkerOverride))
	c.Ext = o.ext()
	o.done()
	return c
}

func decWorkerOverride(d *decoder, n *yaml.Node, ptr string) WorkerOverride {
	o := d.object(n, ptr)
	w := WorkerOverride{Pos: o.pos()}
	w.Worker = field(o, "worker", decString)
	w.Model = field(o, "model", decString)
	w.Harness = field(o, "harness", decHarness(HarnessVariant))
	w.Ext = o.ext()
	o.done()
	return w
}

func decTask(d *decoder, doc *Document) *BenchmarkTask {
	o := d.object(doc.Root, "")
	t := &BenchmarkTask{Suite: doc.Owner, Slug: doc.Name, Path: doc.Path, Pos: o.pos()}
	t.Title = field(o, "title", decString)
	t.Prompt = field(o, "prompt", decString)
	t.SuccessCriteria = field(o, "successCriteria", decString)
	t.Tags = field(o, "tags", decStrings)
	t.StartingRepoRefs = field(o, "startingRepoRefs", listOf(decRepoPin))
	t.Ext = o.ext()
	o.done()
	return t
}
