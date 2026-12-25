package gamemods

import (
	"encoding/json"
	"testing"

	"github.com/Layen-lang/PTCGP-Private-Server/internal/configuration"
	"github.com/Layen-lang/PTCGP-Private-Server/internal/nativemods"
)

func gameSpeed(speed string) Settings {
	return Settings{Modifications: map[string]Entry{GameSpeed: {Enabled: true, Settings: json.RawMessage(`{"speed":` + speed + `}`)}}}
}

func TestGameSpeedBounds(t *testing.T) {
	for speed, valid := range map[string]bool{"1": true, "30": true, "0": false, "31": false, "-2": false, `"3"`: false, "1.5": false} {
		if err := gameSpeed(speed).Validate(); (err == nil) != valid {
			t.Errorf("speed %s: %v", speed, err)
		}
	}
	online := gameSpeed("2")
	online.Modifications[GameSpeed] = Entry{Enabled: true, Official: true, Settings: json.RawMessage(`{"speed":2}`)}
	if online.Validate() == nil {
		t.Error("the game speed must not be kept in official mode")
	}
}

func TestGameSpeedChangesWithoutInstalling(t *testing.T) {
	s := Open(t.TempDir())
	const serial = "emulator-5554"
	if s.GameSpeed(serial, true) != 1 || s.SetGameSpeed(serial, 3) == nil {
		t.Fatal("nothing is applied yet")
	}
	settings := gameSpeed("2")
	if err := s.SaveSettings(serial, settings); err != nil {
		t.Fatal(err)
	}
	if s.GameSpeed(serial, true) != 1 || s.SetGameSpeed(serial, 3) == nil {
		t.Fatal("saved settings apply only with Apply")
	}
	if err := s.setApplied(serial, settings.nativeOnly(), nil); err != nil {
		t.Fatal(err)
	}
	if modules := s.NativeModules(serial, true); len(modules) != 1 || modules[0] != nativemods.Speed {
		t.Fatalf("modules %v", modules)
	}
	if err := s.SetGameSpeed(serial, 6); err != nil {
		t.Fatal(err)
	}
	if s.SetGameSpeed(serial, MaxGameSpeed+1) == nil {
		t.Fatal("a speed out of bounds was accepted")
	}
	if got := s.GameSpeed(serial, true); got != 6 {
		t.Fatalf("speed %d", got)
	}
	if s.GameSpeed(serial, false) != 1 || len(s.NativeModules(serial, false)) != 0 {
		t.Fatal("official mode must keep the normal speed")
	}
	if s.Status(t.Context(), configuration.Config{}, serial).Pending {
		t.Fatal("a speed already changed must not be pending")
	}
}
