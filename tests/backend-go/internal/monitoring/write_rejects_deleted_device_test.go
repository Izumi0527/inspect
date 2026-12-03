package monitoring_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"go.uber.org/zap"

	"github.com/your-org/inspect-system/backend-go/internal/monitoring"
)

// 采集任务开始时一次性加载设备列表再逐台写入：任务进行中被删除的设备仍会走到写入。
// 删设备已清掉它的监控数据，写入不校验就会产生新的孤儿行；统计卡、流量聚合不按名字过滤，
// 会被这些样本污染到下次重启清理为止。写入前先确认设备仍在，不在就拒绝、不开事务。
func TestWriteDeviceMetrics_RejectsDeletedDevice(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()
	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	mock.ExpectQuery(`SELECT id FROM "devices" WHERE id = \$1 LIMIT \$2`).
		WithArgs(6, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))

	cpu := 12.5
	collectedAt := monitoring.FlexibleTime{Time: time.Date(2026, 10, 11, 14, 0, 0, 0, time.UTC)}
	_, err := writer.WriteDeviceMetrics(context.Background(), monitoring.DeviceMetricsRequest{
		DeviceID:    6,
		Metrics:     map[string]monitoring.MetricValue{"cpu_usage": {Value: &cpu}},
		CollectedAt: &collectedAt,
	})
	if !errors.Is(err, monitoring.ErrDeviceNotFound) {
		t.Fatalf("err = %v, want ErrDeviceNotFound", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("设备不存在时不应开事务写入: %v", err)
	}
}

// 没有任何可写指标时先于设备校验早退，不多查一次库。
func TestWriteDeviceMetrics_NoMetricsSkipsDeviceLookup(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()
	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	_, err := writer.WriteDeviceMetrics(context.Background(), monitoring.DeviceMetricsRequest{DeviceID: 6})
	if !errors.Is(err, monitoring.ErrNoMetrics) {
		t.Fatalf("err = %v, want ErrNoMetrics", err)
	}

	// 空白身份字段与仅 LLDPStatus 不可达标记在无任何指标时同样触发 ErrNoMetrics。
	_, err = writer.WriteDeviceMetrics(context.Background(), monitoring.DeviceMetricsRequest{
		DeviceID: 6,
		Identity: &monitoring.DeviceIdentity{
			Model:      "   ",
			LLDPStatus: "mib_unreachable",
		},
	})
	if !errors.Is(err, monitoring.ErrNoMetrics) {
		t.Fatalf("blank identity err = %v, want ErrNoMetrics", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// 仅采集到设备静态身份档案（型号/版本/设备类型），其余时序指标与接口为空时，
// 仍应进事务更新设备档案而不返回 ErrNoMetrics 丢弃。
func TestWriteDeviceMetrics_IdentityOnlyUpdatesDeviceWithoutErrNoMetrics(t *testing.T) {
	db, mock, cleanup := newMonitoringGormDBWithSQLMock(t)
	defer cleanup()
	writer := monitoring.NewMetricsWriter(db, nil, zap.NewNop())

	mock.ExpectQuery(`SELECT id FROM "devices" WHERE id = \$1 LIMIT \$2`).
		WithArgs(12, 1).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(12))

	mock.ExpectBegin()
	mock.ExpectExec(`SAVEPOINT`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "devices" SET "model"=\$1 WHERE id = \$2 AND \(model IS NULL OR model <> \$3\)`).
		WithArgs("S2700-9TP-SI-AC", 12, "S2700-9TP-SI-AC").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "devices" SET "firmware_version"=\$1 WHERE id = \$2 AND \(firmware_version IS NULL OR firmware_version <> \$3\)`).
		WithArgs("V100R006C05", 12, "V100R006C05").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`SAVEPOINT`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`UPDATE "devices" SET "detected_device_type"=\$1 WHERE id = \$2 AND \(detected_device_type IS NULL OR detected_device_type <> \$3\)`).
		WithArgs("switch", 12, "switch").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	res, err := writer.WriteDeviceMetrics(context.Background(), monitoring.DeviceMetricsRequest{
		DeviceID: 12,
		Identity: &monitoring.DeviceIdentity{
			Model:              "S2700-9TP-SI-AC",
			FirmwareVersion:    "V100R006C05",
			DetectedDeviceType: "switch",
		},
	})
	if err != nil {
		t.Fatalf("WriteDeviceMetrics() error = %v", err)
	}
	if res.DeviceMetrics != 0 || res.InterfaceMetrics != 0 {
		t.Fatalf("unexpected WriteResult = %+v, want 0/0", res)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations not met: %v", err)
	}
}
