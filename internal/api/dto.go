package api

import (
	"encoding/json"
	"time"

	"optimus-sentinel/internal/alert"
	"optimus-sentinel/internal/model"
	"optimus-sentinel/internal/scoring"
	"optimus-sentinel/internal/store"
)

// In every answer, null means that the value is not available.

type driveDTO struct {
	ID           string              `json:"id"`
	Model        *string             `json:"model"`
	Kind         model.Kind          `json:"kind"`
	Status       scoring.Status      `json:"status"`
	Score        *int                `json:"score"`
	Confidence   *scoring.Confidence `json:"confidence"`
	Stale        bool                `json:"stale"`
	TemperatureC *int                `json:"temperature_c"`
	LastReadAt   *time.Time          `json:"last_read_at"` // last successful reading
	LastStatus   *model.ReadStatus   `json:"last_status"`  // of the last attempt
}

type driveDetailDTO struct {
	Device     deviceDTO         `json:"device"`
	Assessment *assessmentDTO    `json:"assessment"`
	Metrics    *metricsDTO       `json:"metrics"` // of the last successful reading
	LastReadAt *time.Time        `json:"last_read_at"`
	LastStatus *model.ReadStatus `json:"last_status"`
	// Those that scoring uses. nil before the first successful reading.
	TemperatureLimits *temperatureLimitsDTO `json:"temperature_limits"`
}

type temperatureLimitsDTO struct {
	WarnC int `json:"warn_c"`
	CritC int `json:"crit_c"`
	// Whether the drive does not report that limit itself.
	WarnDefault bool `json:"default"`
	CritDefault bool `json:"crit_default"`
}

type deviceDTO struct {
	ID             string          `json:"id"`
	Model          *string         `json:"model"`
	Serial         *string         `json:"serial"`
	Firmware       *string         `json:"firmware"`
	WWN            *string         `json:"wwn"`
	Path           *string         `json:"path"`
	Protocol       *model.Protocol `json:"protocol"`
	Kind           model.Kind      `json:"kind"`
	CapacityBytes  *uint64         `json:"capacity_bytes"`
	RatingTBWBytes *uint64         `json:"rating_tbw_bytes"`
	WeakIdentity   bool            `json:"weak_identity"`
}

type assessmentDTO struct {
	AssessedAt     time.Time          `json:"assessed_at"`
	Score          *int               `json:"score"`
	Status         scoring.Status     `json:"status"`
	Confidence     scoring.Confidence `json:"confidence"`
	Stale          bool               `json:"stale"`
	Reasons        []reasonDTO        `json:"reasons"`
	Wear           wearDTO            `json:"wear"`
	RulesetVersion string             `json:"ruleset_version"`
}

// reasonDTO has either a penalty or a cap.
type reasonDTO struct {
	RuleID  string `json:"rule_id"`
	Message string `json:"message"`
	Penalty *int   `json:"penalty"`
	Cap     *int   `json:"cap"`
}

type wearDTO struct {
	Available     bool    `json:"available"`
	OverFiveYears bool    `json:"over_five_years"`
	MinDays       *int    `json:"min_days"`
	MaxDays       *int    `json:"max_days"`
	Method        *string `json:"method"`
	Reason        *string `json:"reason"`
}

// errorCounters are the counters that the history shows as well.
type errorCounters struct {
	MediaErrors          *uint64 `json:"media_errors"`
	ErrorLogEntries      *uint64 `json:"error_log_entries"`
	ReallocatedSectors   *uint64 `json:"reallocated_sectors"`
	ReportedUncorrect    *uint64 `json:"reported_uncorrect"`
	PendingSectors       *uint64 `json:"pending_sectors"`
	OfflineUncorrectable *uint64 `json:"offline_uncorrectable"`
	CRCErrors            *uint64 `json:"crc_errors"`
}

type metricsDTO struct {
	TemperatureC      *int    `json:"temperature_c"`
	TempWarnC         *int    `json:"temp_warn_c"`
	TempCritC         *int    `json:"temp_crit_c"`
	PercentageUsed    *int    `json:"percentage_used"`
	AvailableSparePct *int    `json:"available_spare_pct"`
	SpareThresholdPct *int    `json:"spare_threshold_pct"`
	PowerOnHours      *uint64 `json:"power_on_hours"`
	PowerCycles       *uint64 `json:"power_cycles"`
	BytesWritten      *uint64 `json:"bytes_written"`
	BytesRead         *uint64 `json:"bytes_read"`
	UnsafeShutdowns   *uint64 `json:"unsafe_shutdowns"`
	errorCounters
	CriticalWarning       *uint8 `json:"critical_warning"`
	SmartPassed           *bool  `json:"smart_passed"`
	PrefailBelowThreshold *bool  `json:"prefail_below_threshold"`
}

type pointDTO struct {
	TakenAt        time.Time        `json:"taken_at"`
	Status         model.ReadStatus `json:"status"`
	TemperatureC   *int             `json:"temperature_c"`
	BytesWritten   *uint64          `json:"bytes_written"`
	PercentageUsed *int             `json:"percentage_used"`
	errorCounters
}

type alertDTO struct {
	ID             int64       `json:"id"`
	DeviceID       string      `json:"device_id"`
	RuleID         string      `json:"rule_id"`
	Severity       string      `json:"severity"`
	State          alert.State `json:"state"`
	Message        string      `json:"message"`
	OpenedAt       time.Time   `json:"opened_at"`
	ResolvedAt     *time.Time  `json:"resolved_at"`
	LastNotifiedAt *time.Time  `json:"last_notified_at"`
}

type statusDTO struct {
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
}

type notificationDTO struct {
	ID          int64       `json:"id"` // for the next ?after=
	AlertID     int64       `json:"alert_id"`
	DeviceID    string      `json:"device_id"`
	DeviceModel *string     `json:"device_model"`
	RuleID      string      `json:"rule_id"`
	Severity    string      `json:"severity"`
	State       alert.State `json:"state"`
	Message     string      `json:"message"`
	OpenedAt    time.Time   `json:"opened_at"`
	CreatedAt   time.Time   `json:"created_at"`
}

type settingsDTO struct {
	IntervalMinutes int        `json:"interval_minutes"`
	Webhook         webhookDTO `json:"webhook"`
}

// webhookDTO never holds the URL: it may contain a token.
type webhookDTO struct {
	Configured bool    `json:"configured"`
	Error      *string `json:"error"` // why a configured webhook cannot be used
}

// optional is a field of a request, which may be left out or null.
type optional[T any] struct {
	set, null bool
	value     T
}

func (o *optional[T]) UnmarshalJSON(data []byte) error {
	o.set, o.null = true, string(data) == "null"
	return json.Unmarshal(data, &o.value)
}

type helloRequest struct {
	Nonce string `json:"nonce"`
}

// sessionRequest has either a nonce and a proof or a code.
type sessionRequest struct {
	Nonce optional[string] `json:"nonce"`
	Proof optional[string] `json:"proof"`
	Code  optional[string] `json:"code"`
}

type ratingRequest struct {
	RatingTBWBytes optional[uint64] `json:"rating_tbw_bytes"`
}

type settingsRequest struct {
	IntervalMinutes optional[int]    `json:"interval_minutes"`
	WebhookURL      optional[string] `json:"webhook_url"`
	WebhookSecret   optional[string] `json:"webhook_secret"`
}

var severityNames = map[alert.Severity]string{alert.Info: "info", alert.Warning: "warning", alert.Critical: "critical"}

// known returns nil for the zero value, which stands for "not available".
func known[T comparable](v T) *T {
	var zero T
	if v == zero {
		return nil
	}
	return &v
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func toDevice(d model.Device) deviceDTO {
	return deviceDTO{ID: d.ID, Model: known(d.Model), Serial: known(d.Serial), Firmware: known(d.Firmware),
		WWN: known(d.WWN), Path: known(d.Path), Protocol: known(d.Protocol), Kind: d.Kind,
		CapacityBytes: d.CapacityBytes, RatingTBWBytes: d.RatingTBWBytes, WeakIdentity: d.WeakIdentity}
}

func toAssessment(a scoring.Assessment, at time.Time) *assessmentDTO {
	out := &assessmentDTO{AssessedAt: at, Score: a.Score, Status: a.Status, Confidence: a.Confidence, Stale: a.Stale,
		Reasons: []reasonDTO{}, RulesetVersion: a.RulesetVersion,
		Wear: wearDTO{Available: a.Wear.Available, OverFiveYears: a.Wear.OverFiveYears,
			Method: known(a.Wear.Method), Reason: known(a.Wear.Reason)}}
	if a.Wear.Available {
		out.Wear.MinDays, out.Wear.MaxDays = &a.Wear.MinDays, &a.Wear.MaxDays
	}
	for _, r := range a.Reasons {
		reason := reasonDTO{RuleID: r.RuleID, Message: r.Message, Cap: r.Cap}
		if r.Cap == nil {
			reason.Penalty = &r.Penalty
		}
		out.Reasons = append(out.Reasons, reason)
	}
	return out
}

func toCounters(m model.Metrics) errorCounters {
	return errorCounters{MediaErrors: m.MediaErrors, ErrorLogEntries: m.ErrorLogEntries,
		ReallocatedSectors: m.ReallocatedSectors, ReportedUncorrect: m.ReportedUncorrect,
		PendingSectors: m.PendingSectors, OfflineUncorrectable: m.OfflineUncorrectable, CRCErrors: m.CRCErrors}
}

func toMetrics(m model.Metrics) *metricsDTO {
	return &metricsDTO{TemperatureC: m.TemperatureC, TempWarnC: m.TempWarnC, TempCritC: m.TempCritC,
		PercentageUsed: m.PercentageUsed, AvailableSparePct: m.AvailableSparePct, SpareThresholdPct: m.SpareThreshold,
		PowerOnHours: m.PowerOnHours, PowerCycles: m.PowerCycles, BytesWritten: m.BytesWritten, BytesRead: m.BytesRead,
		UnsafeShutdowns: m.UnsafeShutdowns, errorCounters: toCounters(m), CriticalWarning: m.CriticalWarning,
		SmartPassed: m.SmartPassed, PrefailBelowThreshold: m.PrefailBelowThreshold}
}

func toPoint(s model.Snapshot) pointDTO {
	m := s.Metrics
	return pointDTO{TakenAt: s.TakenAt, Status: s.Status, TemperatureC: m.TemperatureC, BytesWritten: m.BytesWritten,
		PercentageUsed: m.PercentageUsed, errorCounters: toCounters(m)}
}

func toAlert(a alert.Alert) alertDTO {
	return alertDTO{ID: a.ID, DeviceID: a.DeviceID, RuleID: a.RuleID, Severity: severityNames[a.Severity], State: a.State,
		Message: a.Message, OpenedAt: a.OpenedAt, ResolvedAt: timePtr(a.ResolvedAt), LastNotifiedAt: timePtr(a.LastNotifiedAt)}
}

func toNotification(q store.Queued, deviceModel string) notificationDTO {
	a := q.Alert
	return notificationDTO{ID: q.ID, AlertID: a.ID, DeviceID: q.DeviceID, DeviceModel: known(deviceModel), RuleID: a.RuleID,
		Severity: severityNames[a.Severity], State: a.State, Message: a.Message, OpenedAt: a.OpenedAt, CreatedAt: q.CreatedAt}
}
