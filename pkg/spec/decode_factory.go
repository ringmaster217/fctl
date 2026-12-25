package spec

import (
	"go.yaml.in/yaml/v3"
)

func decRepoRef(d *decoder, n *yaml.Node, ptr string) RepoRef {
	o := d.object(n, ptr)
	r := RepoRef{Pos: o.pos()}
	r.Owner = field(o, "owner", decString)
	r.Name = field(o, "name", decString)
	r.CodeForge = field(o, "codeForge", decString)
	r.Ext = o.ext()
	o.done()
	return r
}

func decHarness(role HarnessRole) decodeFunc[Harness] {
	return func(d *decoder, n *yaml.Node, ptr string) Harness {
		o := d.object(n, ptr)
		h := Harness{Pos: o.pos(), Role: role}
		h.Type = field(o, "type", decString)
		h.Model = field(o, "model", decString)
		h.ReasoningLevel = field(o, "reasoningLevel", decString)
		h.Auth = field(o, "auth", decHarnessAuth)
		h.Ext = o.ext()
		o.done()
		return h
	}
}

func decHarnessAuth(d *decoder, n *yaml.Node, ptr string) HarnessAuth {
	o := d.object(n, ptr)
	a := HarnessAuth{Pos: o.pos()}
	a.Source = field(o, "source", decString)
	a.SecretName = field(o, "secretName", decString)
	a.Ext = o.ext()
	o.done()
	return a
}

func decMCPServers(d *decoder, n *yaml.Node, ptr string) Map[MCPServer] {
	return mapOf(decMCPServer)(d, n, ptr)
}

func decMCPServer(d *decoder, n *yaml.Node, ptr string) MCPServer {
	o := d.object(n, ptr)
	s := MCPServer{Pos: o.pos()}
	s.Command = field(o, "command", decString)
	s.Args = field(o, "args", decStrings)
	s.Env = field(o, "env", fieldMapOf(decString))
	s.URL = field(o, "url", decString)
	s.Headers = field(o, "headers", fieldMapOf(decString))
	s.Ext = o.ext()
	o.done()
	return s
}

func decNetworkPolicy(d *decoder, n *yaml.Node, ptr string) NetworkPolicy {
	o := d.object(n, ptr)
	p := NetworkPolicy{Pos: o.pos()}
	p.AllowedHosts = field(o, "allowedHosts", decStrings)
	p.DeniedHosts = field(o, "deniedHosts", decStrings)
	p.Ext = o.ext()
	o.done()
	return p
}

func decHookSource(d *decoder, n *yaml.Node, ptr string) HookSource {
	o := d.object(n, ptr)
	h := HookSource{Pos: o.pos()}
	h.Format = field(o, "format", decString)
	h.Path = field(o, "path", decString)
	h.Repository = field(o, "repository", decRepoRef)
	h.Strict = field(o, "strict", decBool)
	h.OnAsk = field(o, "onAsk", decString)
	h.AllowDeferred = field(o, "allowDeferred", decBool)
	h.Ext = o.ext()
	o.done()
	return h
}

func decManifest(d *decoder, doc *Document) *Manifest {
	o := d.object(doc.Root, "")
	m := &Manifest{Path: doc.Path, Pos: o.pos()}
	m.SchemaVersion = field(o, "schemaVersion", decString)
	m.Name = field(o, "name", decString)
	m.Description = field(o, "description", decString)
	m.CodeForges = field(o, "codeForges", decStrings)
	m.Repositories = field(o, "repositories", listOf(decRepository))
	m.Secrets = field(o, "secrets", decStrings)
	m.MCPServers = field(o, "mcpServers", decMCPServers)
	m.Hooks = field(o, "hooks", listOf(decHookSource))
	m.NetworkPolicy = field(o, "networkPolicy", decNetworkPolicy)
	m.CloudProviders = field(o, "cloudProviders", decCloudProviders)
	m.Integrations = field(o, "integrations", listOf(decIntegration))
	m.WorkerDefaults = field(o, "workerDefaults", decWorkerDefaults)
	m.ScorerDefaults = field(o, "scorerDefaults", decScorerDefaults)
	m.Blueprint = field(o, "blueprint", decBlueprint)
	m.Ext = o.ext()
	o.done()
	return m
}

func decRepository(d *decoder, n *yaml.Node, ptr string) Repository {
	o := d.object(n, ptr)
	r := Repository{Pos: o.pos()}
	r.Owner = field(o, "owner", decString)
	r.Name = field(o, "name", decString)
	r.CodeForge = field(o, "codeForge", decString)
	r.Deferred = field(o, "deferred", decBool)
	r.Ext = o.ext()
	o.done()
	return r
}

func decIntegration(d *decoder, n *yaml.Node, ptr string) Integration {
	o := d.object(n, ptr)
	i := Integration{Pos: o.pos()}
	i.Type = field(o, "type", decString)
	i.Ext = o.ext()
	o.done()
	return i
}

func decCloudProviders(d *decoder, n *yaml.Node, ptr string) CloudProviders {
	o := d.object(n, ptr)
	c := CloudProviders{Pos: o.pos()}
	c.GCP = field(o, "gcp", decGCPProvider)
	c.AWS = field(o, "aws", decAWSProvider)
	c.Ext = o.ext()
	o.done()
	return c
}

func decGCPProvider(d *decoder, n *yaml.Node, ptr string) GCPProvider {
	o := d.object(n, ptr)
	g := GCPProvider{Pos: o.pos()}
	g.ProjectNumber = field(o, "projectNumber", decString)
	g.ServiceAccountEmail = field(o, "serviceAccountEmail", decString)
	g.WorkloadIdentityFederationPoolID = field(o, "workloadIdentityFederationPoolId", decString)
	g.WorkloadIdentityFederationProviderID = field(o, "workloadIdentityFederationProviderId", decString)
	g.Ext = o.ext()
	o.done()
	return g
}

func decAWSProvider(d *decoder, n *yaml.Node, ptr string) AWSProvider {
	o := d.object(n, ptr)
	a := AWSProvider{Pos: o.pos()}
	a.RoleARN = field(o, "roleArn", decString)
	a.Ext = o.ext()
	o.done()
	return a
}

func decWorkerDefaults(d *decoder, n *yaml.Node, ptr string) WorkerDefaults {
	o := d.object(n, ptr)
	w := WorkerDefaults{Pos: o.pos()}
	w.Model = field(o, "model", decString)
	w.Harness = field(o, "harness", decHarness(HarnessDefault))
	w.Runner = field(o, "runner", decString)
	w.Secrets = field(o, "secrets", decStrings)
	w.MCPServers = field(o, "mcpServers", decMCPServers)
	w.Hooks = field(o, "hooks", listOf(decHookSource))
	w.Ext = o.ext()
	o.done()
	return w
}

func decScorerDefaults(d *decoder, n *yaml.Node, ptr string) ScorerDefaults {
	o := d.object(n, ptr)
	s := ScorerDefaults{Pos: o.pos()}
	s.Model = field(o, "model", decString)
	s.Runner = field(o, "runner", decString)
	s.Secrets = field(o, "secrets", decStrings)
	s.MCPServers = field(o, "mcpServers", decMCPServers)
	s.Ext = o.ext()
	o.done()
	return s
}
