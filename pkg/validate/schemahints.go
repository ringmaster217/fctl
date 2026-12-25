package validate

import "strings"

// schemaHints explains why a conditional rule exists. The schemas encode
// cross-field rules as if/then/else, not and oneOf, which yield messages that
// are correct but do not say why. Keys are schema locations as
// schemas.Set.Relative returns them; a finding uses the entry whose key equals
// its hint location or is a "/"-segment prefix of it, the longest first.
var schemaHints = map[string]string{
	"common.schema.json#/$defs/modelXorHarnessRequired/oneOf": `model: X is shorthand for the default harness running X; set model or harness, not both`,
	"common.schema.json#/$defs/modelXorHarnessOptional":       `model: X is shorthand for the default harness running X; set harness.model instead, or remove harness`,
	"common.schema.json#/$defs/harnessOverride/allOf/1/anyOf": `a harness override must set at least one of type, model, reasoningLevel or auth; a null type or model does not count`,
	"common.schema.json#/$defs/mcpServerEntry/oneOf":          `an MCP server runs either a local command (stdio) or a remote url (HTTP)`,
	"common.schema.json#/$defs/mcpServerEntry/allOf/0/then":   `args and env only apply to a command (stdio) server`,
	"common.schema.json#/$defs/mcpServerEntry/allOf/1/then":   `headers only apply to a url (HTTP) server`,
	"common.schema.json#/$defs/harnessAuth/then":              `source: secret needs secretName; source: environment must not set it`,
	"common.schema.json#/$defs/hookSource/then":               `allowDeferred: true needs a repository`,

	"factory.schema.json#/$defs/blueprint/then/properties":      `a blueprint that sets extends imports a shared blueprint, so it cannot also set worker, start or stages`,
	"factory.schema.json#/$defs/blueprint/else":                 `a blueprint without extends is written out in full: it needs worker, start and stages`,
	"factory.schema.json#/$defs/blueprint/else/properties":      `params, staffing, workers and gateOverrides only apply when the blueprint sets extends`,
	"factory.schema.json#/$defs/blueprintStage/then/properties": `a stage that sets extends imports a shared blueprint, so it cannot also set worker, prompt, start or stages`,
	"factory.schema.json#/$defs/blueprintStage/else":            `a stage that does not set extends needs a worker`,
	"factory.schema.json#/$defs/blueprintStage/else/properties": `params, staffing, workers and gateOverrides only apply to a stage that sets extends`,
	"factory.schema.json#/$defs/blueprintStage/else/oneOf":      `a stage is either a leaf with a prompt, or a nested scope with start and stages`,

	"automation.schema.json#/allOf/1/then":               `an automation that targets a stage cannot also set worker or per-run overrides (model, harness, runner, secrets, mcpServers, requiredRepos)`,
	"automation.schema.json#/$defs/trigger/allOf/0/then": `a trigger with provider: schedule and event: cron_fired needs schedule.cron`,
	"automation.schema.json#/$defs/trigger/allOf/0/else": `only a trigger with provider: schedule and event: cron_fired takes a schedule`,

	"runner.schema.json#/allOf/0/then": `a Linux runner (the default when platform.os is omitted) needs platform.linux.dockerImage and no platform.mac block`,
	"runner.schema.json#/allOf/1/then": `a macOS runner cannot have a platform.linux block`,
	"runner.schema.json#/allOf/2/then": `a Windows runner cannot have platform.linux or platform.mac blocks`,

	"webhook.schema.json#/allOf/0/then": `authMode: signature needs a signatureScheme`,
	"webhook.schema.json#/allOf/0/else": `signatureScheme is only used with authMode: signature`,

	"scorer.schema.json#/oneOf":          `a scorer targets workers, stages, or the whole task (scopeMode: task); pick exactly one`,
	"benchmark-suite.schema.json#/oneOf": `a suite benchmarks one worker, one stage, or the whole task (scopeMode: task); pick exactly one`,
}

// tableHint returns the schemaHints entry for loc or its nearest ancestor
// location. It never matches a bare schema root such as "scorer.schema.json#".
func tableHint(loc string) string {
	hash := strings.IndexByte(loc, '#')
	for {
		if h, ok := schemaHints[loc]; ok {
			return h
		}
		i := strings.LastIndexByte(loc, '/')
		if i < 0 || i <= hash+1 {
			return ""
		}
		loc = loc[:i]
	}
}
