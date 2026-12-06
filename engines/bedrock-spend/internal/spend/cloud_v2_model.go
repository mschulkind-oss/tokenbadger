package spend

import (
	"regexp"
	"strings"
)

var v2Alias = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9.:-]{0,511}(?:\[1m\])?$`)
var v2ARN = regexp.MustCompile(`^arn:(aws|aws-us-gov|aws-cn):bedrock:([a-z]{2}(?:-[a-z]+)+-[0-9]):([0-9]{12})?:(foundation-model|inference-profile|application-inference-profile)[/:]([A-Za-z0-9][A-Za-z0-9_.:-]{0,511})$`)

func safeModelEvidence(v any) map[string]any {
	m := object(v)
	if m["state"] != "observed" {
		return availability(v, "id", "")
	}
	source, ok := m["source"].(string)
	if !ok || !validEvidenceSource(v) {
		return map[string]any{"state": "invalid", "reason": "privacy-rejected"}
	}
	model := object(m["value"])
	identifier, ok := model["identifier"].(string)
	if !ok {
		return map[string]any{"state": "invalid", "reason": "privacy-rejected"}
	}
	safe := map[string]any{}
	valid := false
	if model["kind"] == "model-or-alias" && v2Alias.MatchString(identifier) && safeV2ID(strings.TrimSuffix(identifier, "[1m]")) {
		safe["identifier"] = identifier
		safe["kind"] = "model-or-alias"
		valid = true
	}
	if model["kind"] == "bedrock-arn" && len(identifier) <= 2048 {
		match := v2ARN.FindStringSubmatch(identifier)
		if len(match) == 6 && safeV2ID(match[5]) && model["partition"] == match[1] && model["resource_region"] == match[2] && model["resource_type"] == match[4] && model["resource_id"] == match[5] {
			accountOK := match[4] == "foundation-model" && match[3] == "" && model["account"] == nil || match[4] != "foundation-model" && match[3] != "" && model["account"] == match[3]
			if accountOK {
				for _, k := range []string{"identifier", "kind", "partition", "resource_region", "resource_type", "resource_id", "account"} {
					safe[k] = model[k]
				}
				valid = true
			}
		}
	}
	if !valid {
		return map[string]any{"state": "invalid", "reason": "privacy-rejected"}
	}
	return map[string]any{"state": "observed", "source": source, "value": safe}
}
