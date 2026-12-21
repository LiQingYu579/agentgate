package review

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestModelsFromCLI(t *testing.T) {
	var out bytes.Buffer
	in := `{"id":1,"result":{}}
 {"method":"notification"}
 {"id":2,"result":{"data":[
 {"model":"alpha","isDefault":true,"defaultReasoningEffort":"high","supportedReasoningEfforts":[{"reasoningEffort":"high"},{"reasoningEffort":"--bad"}]},
 {"model":"hidden","hidden":true,"supportedReasoningEfforts":[{"reasoningEffort":"high"}]},
 {"model":"--config","supportedReasoningEfforts":[{"reasoningEffort":"high"}]}],"nextCursor":"second"}}
 {"id":3,"result":{"data":[{"model":"beta","supportedReasoningEfforts":[{"reasoningEffort":"none"}]}]}}`
	models, err := readModels(json.NewEncoder(&out), json.NewDecoder(strings.NewReader(in)))
	if err != nil || len(models) != 2 || !models[0].Default || models[0].Name != "alpha" || len(models[0].Efforts) != 1 || models[1].Name != "beta" || !strings.Contains(out.String(), `"cursor":"second"`) {
		t.Fatal(models, err, out.String())
	}
}
