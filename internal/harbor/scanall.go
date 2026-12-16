package harbor

import (
	"context"

	"github.com/goharbor/go-client/pkg/sdk/v2.0/client/scan_all"
	"github.com/goharbor/go-client/pkg/sdk/v2.0/models"
)

// scanAllScheduleNone is the schedule type that, sent as an update, removes Harbor's scan-all schedule.
const scanAllScheduleNone = "None"

// ScanAllSchedule is Harbor's schedule of the "scan all" job.
type ScanAllSchedule struct {
	// ID is Harbor's ID of the schedule. Harbor gives the schedule a new ID on every change.
	ID int64
	// Type is the label Harbor shows: Hourly, Daily, Weekly or Custom.
	Type string
	// Cron is the Harbor cron expression with six fields (seconds first).
	Cron string
}

// scanAllScheduleFromModel returns the schedule in Harbor's answer, or nil when Harbor has none. Harbor answers null,
// or a schedule of type None, when no schedule is set.
func scanAllScheduleFromModel(model *models.Schedule) *ScanAllSchedule {
	if model == nil || model.Schedule == nil || model.Schedule.Type == "" || model.Schedule.Type == scanAllScheduleNone {
		return nil
	}

	return &ScanAllSchedule{ID: model.ID, Type: model.Schedule.Type, Cron: model.Schedule.Cron}
}

func scanAllScheduleModel(scheduleType, cron string) *models.Schedule {
	return &models.Schedule{Schedule: &models.ScheduleObj{Type: scheduleType, Cron: cron}}
}

// GetScanAllSchedule returns Harbor's scan-all schedule, or nil when none is set. Harbor answers 412 when it has no
// default scanner.
//
//harbor:permission system scan-all read
func (c *Client) GetScanAllSchedule(ctx context.Context) (*ScanAllSchedule, error) {
	response, err := c.api.ScanAll.GetScanAllSchedule(ctx, scan_all.NewGetScanAllScheduleParams())
	if err != nil {
		return nil, c.fail(err)
	}

	return scanAllScheduleFromModel(response.Payload), nil
}

// CreateScanAllSchedule sets the scan-all schedule. Harbor refuses it with 412 when a schedule is already set.
//
//harbor:permission system scan-all create
func (c *Client) CreateScanAllSchedule(ctx context.Context, scheduleType, cron string) error {
	_, err := c.api.ScanAll.CreateScanAllSchedule(ctx, &scan_all.CreateScanAllScheduleParams{Schedule: scanAllScheduleModel(scheduleType, cron)})

	return c.fail(err)
}

// UpdateScanAllSchedule replaces the scan-all schedule.
//
//harbor:permission system scan-all update
func (c *Client) UpdateScanAllSchedule(ctx context.Context, scheduleType, cron string) error {
	_, err := c.api.ScanAll.UpdateScanAllSchedule(ctx, &scan_all.UpdateScanAllScheduleParams{Schedule: scanAllScheduleModel(scheduleType, cron)})

	return c.fail(err)
}

// DeleteScanAllSchedule removes the scan-all schedule. Harbor removes it through an update to the type None; with no
// schedule set, that changes nothing.
//
//harbor:permission system scan-all update
func (c *Client) DeleteScanAllSchedule(ctx context.Context) error {
	_, err := c.api.ScanAll.UpdateScanAllSchedule(ctx, &scan_all.UpdateScanAllScheduleParams{Schedule: scanAllScheduleModel(scanAllScheduleNone, "")})

	return c.fail(err)
}
