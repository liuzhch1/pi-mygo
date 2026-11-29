package app

import (
	"context"
	"errors"
	"testing"

	"github.com/liuzhch1/pi-mygo/internal/pi"
)

// turnModels is the catalog a sending composer sees: pi's default first, the
// model the user picked second.
func turnModels() (pi.Model, pi.Model) {
	return pi.Model{ID: "opencode-go/deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", Provider: "magpie"},
		pi.Model{ID: "opencode-go/glm-5.3", Name: "GLM-5.3", Provider: "magpie"}
}

func TestTurnKeepsChosenModelWhenSessionStartsOnDefault(t *testing.T) {
	defaultModel, chosen := turnModels()
	a, chat := testApp(t)
	a.models = []pi.Model{defaultModel, chosen}
	a.defaultModel = &defaultModel
	a.modelKey, a.modelChosen = chosen.Key(), true
	chat.modelKey, chat.modelChosen = chosen.Key(), true

	// A session pi has just opened reports the default model.
	state := pi.SessionState{Model: &defaultModel}
	var sent []string
	do := func(ctx context.Context, command string, arguments map[string]any, result any) error {
		sent = append(sent, command)
		if command != "set_model" {
			return nil
		}
		if arguments["provider"] != chosen.Provider || arguments["modelId"] != chosen.ID {
			t.Errorf("set_model arguments = %v, want %s/%s", arguments, chosen.Provider, chosen.ID)
		}
		applied, ok := result.(*pi.Model)
		if !ok {
			t.Fatalf("set_model result = %T, want *pi.Model", result)
		}
		*applied = chosen
		return nil
	}
	if err := a.useChosenModel(context.Background(), do, a.findModel(a.modelKey), &state); err != nil {
		t.Fatalf("useChosenModel: %v", err)
	}
	if len(sent) != 1 || sent[0] != "set_model" {
		t.Fatalf("commands = %v, want one set_model", sent)
	}
	a.applyClientState(chat, state)
	if a.modelKey != chosen.Key() || chat.modelKey != chosen.Key() {
		t.Fatalf("composer fell back to %q / %q, want %q", a.modelKey, chat.modelKey, chosen.Key())
	}
}

func TestTurnSkipsSetModelWhenSessionAlreadyMatches(t *testing.T) {
	defaultModel, chosen := turnModels()
	a, _ := testApp(t)
	a.models = []pi.Model{defaultModel, chosen}
	state := pi.SessionState{Model: &chosen}
	do := func(ctx context.Context, command string, arguments map[string]any, result any) error {
		t.Fatalf("unexpected command %q", command)
		return nil
	}
	if err := a.useChosenModel(context.Background(), do, &chosen, &state); err != nil {
		t.Fatalf("useChosenModel: %v", err)
	}
}

func TestTurnReportsFailedSetModel(t *testing.T) {
	defaultModel, chosen := turnModels()
	a, _ := testApp(t)
	a.models = []pi.Model{defaultModel, chosen}
	state := pi.SessionState{Model: &defaultModel}
	do := func(ctx context.Context, command string, arguments map[string]any, result any) error {
		return errors.New("Model not found: magpie/opencode-go/glm-5.3")
	}
	if err := a.useChosenModel(context.Background(), do, &chosen, &state); err == nil {
		t.Fatal("useChosenModel accepted a rejected set_model")
	}
	if state.Model == nil || state.Model.Key() != defaultModel.Key() {
		t.Fatalf("state model = %v, want the unchanged session model", state.Model)
	}
}
