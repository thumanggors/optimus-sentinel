package store

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
)

func TestSetRating(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	for _, want := range []*uint64{model.Ptr[uint64](600e12), nil, model.Ptr[uint64](math.MaxUint64)} {
		ok, err := s.SetRating(id, want)
		must(t, err)
		device(t, s, "a") // a new reading must not undo it
		d, _, err := s.Device(id)
		must(t, err)
		if !ok || !reflect.DeepEqual(d.RatingTBWBytes, want) {
			t.Errorf("ok %v, rating %v, want %v", ok, d.RatingTBWBytes, want)
		}
	}
	if ok, err := s.SetRating("none", nil); ok || err != nil {
		t.Errorf("unknown device: %v, %v", ok, err)
	}
}

func TestLatestAssessmentAndSnapshots(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	if _, _, ok, err := s.LatestAssessment(id); ok || err != nil {
		t.Fatalf("no assessment yet: %v, %v", ok, err)
	}
	if ok1, last, err := s.LatestSnapshots(id); ok1 != nil || last != nil || err != nil {
		t.Fatalf("no snapshot yet: %v, %v, %v", ok1, last, err)
	}

	want := scoring.Assessment{Score: model.Ptr(20), Status: "critical", Confidence: "low", Stale: true,
		Reasons:        []scoring.Reason{{RuleID: "smart_failed", Message: "m", Cap: model.Ptr(10)}},
		Wear:           scoring.WearEstimate{Reason: "r"},
		RulesetVersion: "v"}
	must(t, s.SaveAssessment(id, t0.Add(time.Hour), scoring.Assessment{Status: "unknown"}))
	must(t, s.SaveAssessment(id, t0, want)) // saved last, although the clock went back
	got, at, ok, err := s.LatestAssessment(id)
	must(t, err)
	if !ok || !at.Equal(t0) || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v at %v, %v", got, at, ok)
	}

	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0, Status: "ok",
		Metrics: model.Metrics{TemperatureC: model.Ptr(41)}}, nil, nil))
	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0.Add(-time.Hour), Status: "failed"}, nil, nil))
	read, last, err := s.LatestSnapshots(id)
	must(t, err)
	if read == nil || *read.Metrics.TemperatureC != 41 || last == nil || last.Status != "failed" {
		t.Errorf("read %+v, last %+v", read, last)
	}
}

func TestSampledKeepsLastReadingPerBucket(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	for i := range 100 {
		sn := model.Snapshot{DeviceID: id, TakenAt: t0.Add(time.Duration(i) * time.Minute), Status: "ok",
			Metrics: model.Metrics{TemperatureC: model.Ptr(i)}}
		if i == 99 {
			sn.Status, sn.Metrics = "standby", model.Metrics{} // must not hide the reading before it
		}
		must(t, s.SaveSnapshot(sn, nil, nil))
	}
	got, err := s.Sampled(context.Background(), id, time.Time{}, time.Time{}, 10)
	must(t, err)
	if len(got) != 10 {
		t.Fatalf("%d points", len(got))
	}
	for i, want := range []int{9, 19, 29, 39, 49, 59, 69, 79, 89, 98} {
		if v := got[i].Metrics.TemperatureC; v == nil || *v != want {
			t.Errorf("point %d = %+v, want %d", i, got[i], want)
		}
	}

	got, err = s.Sampled(context.Background(), id, t0.Add(10*time.Minute), t0.Add(12*time.Minute), 2000)
	must(t, err)
	if len(got) != 3 || *got[0].Metrics.TemperatureC != 10 {
		t.Errorf("limited range: %+v", got)
	}
	if got, err = s.Sampled(context.Background(), "none", time.Time{}, time.Time{}, 10); err != nil || len(got) != 0 {
		t.Errorf("unknown device: %v, %v", got, err)
	}
}

func TestAlertsFilter(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	add := func(rule string, sev alert.Severity, state alert.State) int64 {
		a := alert.Alert{DeviceID: id, RuleID: rule, Severity: sev, State: state, OpenedAt: t0}
		must(t, s.SaveAlert(&a))
		return a.ID
	}
	a := add("a", alert.Critical, "open")
	b := add("b", alert.Warning, "open")
	c := add("c", alert.Critical, "resolved")
	for _, tc := range []struct {
		f    AlertFilter
		want []int64
	}{
		{AlertFilter{Limit: 10}, []int64{c, b, a}},
		{AlertFilter{Limit: 2}, []int64{c, b}},
		{AlertFilter{State: "open", Limit: 10}, []int64{b, a}},
		{AlertFilter{Severity: alert.Critical, Limit: 10}, []int64{c, a}},
		{AlertFilter{State: "open", Severity: alert.Critical, Limit: 10}, []int64{a}},
		{AlertFilter{State: "acknowledged", Limit: 10}, nil},
	} {
		got, err := s.Alerts(tc.f)
		must(t, err)
		var ids []int64
		for _, x := range got {
			ids = append(ids, x.ID)
		}
		if !reflect.DeepEqual(ids, tc.want) {
			t.Errorf("%+v: %v, want %v", tc.f, ids, tc.want)
		}
	}
}

func TestAcknowledgeAlert(t *testing.T) {
	s := newStore(t)
	a := alert.Alert{DeviceID: device(t, s, "a"), RuleID: "r", Severity: alert.Critical, State: "open", OpenedAt: t0}
	must(t, s.SaveAlert(&a))
	must(t, s.AcknowledgeAlert(a.ID))
	got, err := s.ActiveAlerts(a.DeviceID)
	must(t, err)
	if len(got) != 1 || got[0].State != "acknowledged" {
		t.Fatalf("got %+v", got)
	}
	if err := s.AcknowledgeAlert(a.ID); !errors.Is(err, ErrAlertNotOpen) {
		t.Errorf("second time: %v", err)
	}
	if err := s.AcknowledgeAlert(a.ID + 1); !errors.Is(err, ErrAlertNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestSampledStopsWithItsContext(t *testing.T) {
	s := newStore(t)
	id := device(t, s, "a")
	must(t, s.SaveSnapshot(model.Snapshot{DeviceID: id, TakenAt: t0, Status: "ok"}, nil, nil))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Sampled(ctx, id, time.Time{}, time.Time{}, 10); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if got, err := s.Sampled(context.Background(), id, time.Time{}, time.Time{}, 10); err != nil || len(got) != 1 {
		t.Errorf("afterwards: %v, %v", got, err)
	}
}

// Without an index that is in the order of the ids, SQLite reads every row of the
// device to find the last one.
func TestLatestRowsAreFoundByIndex(t *testing.T) {
	s := newStore(t)
	for _, table := range []string{"snapshots", "assessments"} {
		rows, err := s.db.Query(`EXPLAIN QUERY PLAN SELECT * FROM `+table+` WHERE device_id = ? ORDER BY id DESC LIMIT 1`, "x")
		must(t, err)
		var plan []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			must(t, rows.Scan(&id, &parent, &unused, &detail))
			plan = append(plan, detail)
		}
		must(t, rows.Err())
		must(t, rows.Close())
		if got := strings.Join(plan, "; "); !strings.Contains(got, table+"_device ") || strings.Contains(got, "TEMP B-TREE") {
			t.Errorf("%s: %s", table, got)
		}
	}
}
