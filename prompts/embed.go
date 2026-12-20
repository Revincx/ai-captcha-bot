package prompts

import _ "embed"

// DecisionsPromptJSON holds the structured Gemini Decisions 2 API prompt configuration
// embedded into the binary at compile time from prompts/decisions_prompt.json.
//
//go:embed decisions_prompt.json
var DecisionsPromptJSON []byte
