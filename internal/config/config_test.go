package config

import (
	"reflect"
	"testing"
)

func TestParseInt64List(t *testing.T) {
	tests := []struct {
		in      string
		want    []int64
		wantErr bool
	}{
		{in: "", want: nil},
		{in: "-1001234567890", want: []int64{-1001234567890}},
		{in: " -100123 , 42 ,", want: []int64{-100123, 42}},
		{in: "abc", wantErr: true},
	}
	for _, tt := range tests {
		got, err := parseInt64List(tt.in)
		if (err != nil) != tt.wantErr {
			t.Fatalf("parseInt64List(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
		}
		if !tt.wantErr && !reflect.DeepEqual(got, tt.want) {
			t.Errorf("parseInt64List(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestValidateBot(t *testing.T) {
	t.Setenv("TELEGRAM_BOT_TOKEN", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateBot(); err == nil {
		t.Fatal("expected error for empty TELEGRAM_BOT_TOKEN")
	}
}

func TestParsePairs(t *testing.T) {
	got, err := parsePairs(" tuya-1=Europe/Belgrade , aqara=Europe/Moscow,")
	if err != nil || got["tuya-1"] != "Europe/Belgrade" || got["aqara"] != "Europe/Moscow" || len(got) != 2 {
		t.Fatalf("parsePairs = %v, %v", got, err)
	}
	if _, err := parsePairs("broken"); err == nil {
		t.Error("expected error")
	}
}

func TestParseTempSensors(t *testing.T) {
	got, err := parseTempSensors(" Улица = датчик на улице , Кухня=кухня,")
	if err != nil || len(got) != 2 || got[0] != (TempSensor{"Улица", "датчик на улице"}) || got[1] != (TempSensor{"Кухня", "кухня"}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := parseTempSensors("Улица"); err == nil {
		t.Error("a pair without = must be rejected")
	}
}

func TestParseESPHomes(t *testing.T) {
	got, err := parseESPHomes(" apt : Квартира : tok1 , dacha:Дача:tok2,")
	if err != nil {
		t.Fatalf("parseESPHomes: %v", err)
	}
	want := []ESPHome{
		{ID: "apt", Name: "Квартира", Token: "tok1"},
		{ID: "dacha", Name: "Дача", Token: "tok2"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for _, bad := range []string{
		"broken",
		"id:name",
		":name:tok",
		"id::tok",
		"id:name:",
		"bad|id:Name:tok",
		"a:A:tok,a:B:tok2",
		"a:A:same,b:B:same",
	} {
		if _, err := parseESPHomes(bad); err == nil {
			t.Errorf("parseESPHomes(%q) must fail", bad)
		}
	}
}
