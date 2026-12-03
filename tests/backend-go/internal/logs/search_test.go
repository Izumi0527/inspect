package logs_test

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/your-org/inspect-system/backend-go/internal/logs"
	"go.uber.org/zap"
)

const fiveColSearchClause = `\({1,2}l\.message ILIKE \$\d+ OR l\.raw_message ILIKE \$\d+ OR d\.name ILIKE \$\d+ OR CAST\(d\.ip_address AS TEXT\) ILIKE \$\d+ OR CAST\(l\.source_ip AS TEXT\) ILIKE \$\d+\){1,2}`

func TestListLogs_SearchMatchesDeviceNameIPAndSourceIPWithWildcardEscape(t *testing.T) {
	db, mock, cleanup := newLogsGormDBWithSQLMock(t, sqlmock.QueryMatcherRegexp)
	defer cleanup()

	service := logs.NewService(db, zap.NewNop())

	start := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	escaped := `%core\_sw\%1\\a%`

	mock.ExpectQuery(`(?is)SELECT count\(\*\) FROM device_logs AS l LEFT JOIN devices d ON d\.id = l\.device_id WHERE l\.log_timestamp >= \$\d+ AND `+fiveColSearchClause+` AND l\.self_generated = \$\d+`).
		WithArgs(start, escaped, escaped, escaped, escaped, escaped, false).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery(`(?is)SELECT l\.\*, d\.name AS device_name, d\.ip_address AS device_ip FROM device_logs AS l LEFT JOIN devices d ON d\.id = l\.device_id WHERE l\.log_timestamp >= \$\d+ AND `+fiveColSearchClause+` AND l\.self_generated = \$\d+ ORDER BY l\.log_timestamp desc LIMIT \$\d+`).
		WithArgs(start, escaped, escaped, escaped, escaped, escaped, false, 10).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "message", "raw_message", "device_name", "device_ip"}).
			AddRow(1, 10, "interface up", "raw interface up", "core_sw%1\\a", "10.0.0.1"))

	search := `core_sw%1\a`
	rows, total, err := service.ListLogs(context.Background(), logs.LogFilter{
		StartTime: &start,
		Search:    &search,
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("ListLogs() error = %v", err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("ListLogs() got total=%d len=%d, want 1/1", total, len(rows))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations not met: %v", err)
	}
}

func TestSearchLogs_MatchesDeviceNameIPAndSourceIPWithWildcardEscape(t *testing.T) {
	db, mock, cleanup := newLogsGormDBWithSQLMock(t, sqlmock.QueryMatcherRegexp)
	defer cleanup()

	service := logs.NewService(db, zap.NewNop())

	start := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	escapedPattern := `%192.168.1\_10\%%`

	mock.ExpectQuery(`(?is)SELECT count\(\*\) FROM device_logs AS l LEFT JOIN devices d ON d\.id = l\.device_id WHERE l\.log_timestamp >= \$\d+ AND `+fiveColSearchClause+` AND l\.self_generated = \$\d+`).
		WithArgs(start, escapedPattern, escapedPattern, escapedPattern, escapedPattern, escapedPattern, false).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))

	mock.ExpectQuery(`(?is)SELECT l\.\*, d\.name AS device_name, d\.ip_address AS device_ip FROM device_logs AS l LEFT JOIN devices d ON d\.id = l\.device_id WHERE l\.log_timestamp >= \$\d+ AND `+fiveColSearchClause+` AND l\.self_generated = \$\d+ ORDER BY l\.log_timestamp desc LIMIT \$\d+`).
		WithArgs(start, escapedPattern, escapedPattern, escapedPattern, escapedPattern, escapedPattern, false, 20).
		WillReturnRows(sqlmock.NewRows([]string{"id", "device_id", "message", "raw_message", "device_name", "device_ip"}).
			AddRow(2, 11, "link down", "raw link down", "edge-fw", "192.168.1_10%"))

	rows, total, err := service.SearchLogs(context.Background(), " 192.168.1_10% ", logs.LogFilter{
		StartTime: &start,
		Limit:     20,
	})
	if err != nil {
		t.Fatalf("SearchLogs() error = %v", err)
	}
	if total != 1 || len(rows) != 1 {
		t.Fatalf("SearchLogs() got total=%d len=%d, want 1/1", total, len(rows))
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations not met: %v", err)
	}
}
