package netease

import (
	"io"
	"net/http"
	"net/http/cookiejar"
	"strings"
	"testing"
)

func TestWeekAndAllRanking(t *testing.T) {
	old := httpClient
	defer func() { httpClient = old }()

	var gotUID, gotType string
	jar, _ := cookiejar.New(nil)
	httpClient = &http.Client{Jar: jar, Transport: browseTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/v1/play/record" {
			t.Fatalf("unexpected request: %s", r.URL)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		gotUID = r.PostForm.Get("uid")
		gotType = r.PostForm.Get("type")
		var body string
		switch gotType {
		case "1":
			body = `{"code":200,"weekData":[
				{"playCount":12,"score":100,"song":{"id":101,"name":"Week Top","dt":200000,"al":{"id":1,"name":"Alb1"},"ar":[{"id":2,"name":"Art1"}]}},
				{"playCount":4,"score":33,"song":{"id":102,"name":"Week Second","dt":180000,"al":{"id":3,"name":"Alb2"},"ar":[{"id":4,"name":"Art2"}]}}
			]}`
		case "0":
			body = `{"code":200,"allData":[
				{"playCount":55,"score":100,"song":{"id":201,"name":"All Top","dt":210000,"al":{"id":5,"name":"Alb3"},"ar":[{"id":6,"name":"Art3"}]}}
			]}`
		default:
			t.Fatalf("unexpected type %q", gotType)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}

	oldDetails := songDetails
	songDetails = func(ids []int64) ([]Track, error) {
		out := make([]Track, len(ids))
		for i, id := range ids {
			out[i] = Track{ID: id, Privilege: &Privilege{ID: id, St: 0, Pl: 320000}}
		}
		return out, nil
	}
	defer func() { songDetails = oldDetails }()

	week, err := WeekRanking(42)
	if err != nil {
		t.Fatalf("WeekRanking error: %v", err)
	}
	if gotUID != "42" || gotType != "1" {
		t.Fatalf("WeekRanking sent uid=%q type=%q, want 42 and 1", gotUID, gotType)
	}
	if len(week) != 2 {
		t.Fatalf("len(week) = %d, want 2", len(week))
	}
	if week[0].Track.ID != 101 || week[0].Track.Name != "Week Top" || week[0].Plays != 12 || week[0].Score != 100 {
		t.Fatalf("week[0] = %+v", week[0])
	}
	if !week[0].Track.Playable() {
		t.Fatalf("week[0] privilege not filled: %+v", week[0].Track.Privilege)
	}
	if week[1].Track.ID != 102 || week[1].Plays != 4 || week[1].Score != 33 {
		t.Fatalf("week[1] = %+v", week[1])
	}

	all, err := AllRanking(42)
	if err != nil {
		t.Fatalf("AllRanking error: %v", err)
	}
	if gotUID != "42" || gotType != "0" {
		t.Fatalf("AllRanking sent uid=%q type=%q, want 42 and 0", gotUID, gotType)
	}
	if len(all) != 1 || all[0].Track.ID != 201 || all[0].Plays != 55 || all[0].Score != 100 || !all[0].Track.Playable() {
		t.Fatalf("all = %+v", all)
	}
}

func TestWeekRankingEmptyAndError(t *testing.T) {
	old := httpClient
	defer func() { httpClient = old }()

	jar, _ := cookiejar.New(nil)
	body := `{"code":200,"weekData":[]}`
	httpClient = &http.Client{Jar: jar, Transport: browseTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}

	rows, err := WeekRanking(42)
	if err != nil || len(rows) != 0 {
		t.Fatalf("empty weekData = %+v, %v", rows, err)
	}

	body = `{"code":301,"msg":"need login"}`
	if _, err := WeekRanking(42); err == nil {
		t.Fatal("expected error on non-200 code")
	}
}
