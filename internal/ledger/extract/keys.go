package extract

// Prefilter needles: a line holding none of them cannot yield an event.
const (
	needleUsage         = `"usage"`
	needleToolUse       = `"tool_use"`
	needleToolUseResult = `"toolUseResult"`
	needlePiSession     = `"type":"session"`
	needlePiModelChange = `"type":"model_change"`
)

// Line kinds and values.
const (
	typeAssistant = "assistant"
	typeUser      = "user"
	typeToolUse   = "tool_use"
	typeToolRes   = "tool_result"

	piTypeSession       = "session"
	piTypeMessage       = "message"
	piTypeUsage         = "usage"
	piTypeCompaction    = "compaction"
	piTypeBranchSummary = "branch_summary"
	piTypeModelChange   = "model_change"
	piRoleAssistant     = "assistant"

	modelSynthetic   = "<synthetic>"
	providerBdrk     = "amazon-bedrock"
	providerBdrkWord = "bedrock"
	idPrefixBdrk     = "msg_bdrk_"
	wireBdrk         = "anthropic."

	toolAgent = "Agent"
	toolTask  = "Task"
)
