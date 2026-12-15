package http

import (
	"encoding/json"
	"testing"
)

func TestSawingRequestValidation(t *testing.T) {
	const board = `"height_mm":25,"width_mm":150,"length_mm":6000,"species":"Сосна","count":1`
	for _, tt := range []struct {
		log, extraBoard string
		valid           bool
	}{
		{`"count":2`, "", true},
		{`"volume_m3":0.1`, `,"volume_m3":999`, true},
		{`"count":1,"volume_m3":0.25`, `,"volume_m3":0`, true},
		{`"count":0`, "", false},
		{`"count":-1,"volume_m3":1`, "", false},
		{`"count":1,"volume_m3":-1`, "", false},
	} {
		var req CreateSawingRequest
		body := `{"date":"2026-12-15","logs":[{"log_id":12,` + tt.log + `}],"boards":[{` + board + tt.extraBoard + `}]}`
		if err := json.Unmarshal([]byte(body), &req); err != nil {
			t.Fatal(err)
		}
		if err := req.validate(); (err == nil) != tt.valid {
			t.Errorf("%s: ошибка проверки %v", body, err)
		}
		if tt.valid && req.Boards[0].VolumeM3 != 0.023 {
			t.Errorf("%s: объём досок %v", body, req.Boards[0].VolumeM3)
		}
	}
}
