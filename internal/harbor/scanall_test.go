package harbor

import (
	"encoding/json"
	"testing"

	"github.com/goharbor/go-client/pkg/sdk/v2.0/models"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanAllScheduleRequestMatchesHarborsFormat(t *testing.T) {
	encoded, err := json.Marshal(scanAllScheduleModel("Custom", "0 30 3 * * *"))
	require.NoError(t, err)

	// The go-client model also sends its zero read-only times, which Harbor ignores.
	var request struct {
		Schedule map[string]any `json:"schedule"`
	}

	require.NoError(t, json.Unmarshal(encoded, &request))
	assert.Equal(t, "Custom", request.Schedule["type"])
	assert.Equal(t, "0 30 3 * * *", request.Schedule["cron"])
}

func TestScanAllScheduleFromHarborsAnswer(t *testing.T) {
	tests := []struct {
		name  string
		model *models.Schedule
		want  *ScanAllSchedule
	}{
		{name: "null answer", model: nil, want: nil},
		{name: "empty answer", model: &models.Schedule{}, want: nil},
		{name: "type None", model: &models.Schedule{ID: 3, Schedule: &models.ScheduleObj{Type: "None"}}, want: nil},
		{
			name:  "set schedule",
			model: &models.Schedule{ID: 7, Schedule: &models.ScheduleObj{Type: "Daily", Cron: "0 0 0 * * *"}},
			want:  &ScanAllSchedule{ID: 7, Type: "Daily", Cron: "0 0 0 * * *"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, scanAllScheduleFromModel(test.model))
		})
	}
}
