package store

import (
	"context"
	"time"
)

func (s *SQLiteStore) CreateMetricSample(ctx context.Context, m *MetricSample) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO metric_samples (service_id,sampled_at,cpu_percent,mem_used_bytes,mem_limit_bytes,network_rx_bytes,network_tx_bytes,restart_count)
		 VALUES (?,?,?,?,?,?,?,?)`,
		m.ServiceID, m.SampledAt.UTC(), m.CPUPercent, m.MemUsedBytes, m.MemLimitBytes, m.NetworkRXBytes, m.NetworkTXBytes, m.RestartCount)
	if err != nil {
		return err
	}
	if n, err := res.LastInsertId(); err == nil {
		m.ID = n
	}
	return nil
}

func (s *SQLiteStore) ListMetricSamples(ctx context.Context, serviceID ServiceID, since, until time.Time) ([]*MetricSample, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id,service_id,sampled_at,cpu_percent,mem_used_bytes,mem_limit_bytes,network_rx_bytes,network_tx_bytes,restart_count
		 FROM metric_samples WHERE service_id=? AND sampled_at >= ? AND sampled_at <= ? ORDER BY sampled_at,id`,
		serviceID, since.UTC(), until.UTC())
	if err != nil {
		return nil, err
	}
	defer closeRows(rows)
	out := make([]*MetricSample, 0)
	for rows.Next() {
		var m MetricSample
		if err := rows.Scan(&m.ID, &m.ServiceID, &m.SampledAt, &m.CPUPercent, &m.MemUsedBytes, &m.MemLimitBytes,
			&m.NetworkRXBytes, &m.NetworkTXBytes, &m.RestartCount); err != nil {
			return nil, err
		}
		m.SampledAt = m.SampledAt.UTC()
		out = append(out, &m)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) DeleteMetricSamplesBefore(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM metric_samples WHERE sampled_at < ?`, before.UTC())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
