package metrics

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const (
	namespace = "iscsi_nas_provisioner"
)

var (
	// PVC provisioning metrics
	PVCsCreatedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "pvcs_created_total",
		Help:      "Total number of PVCs successfully provisioned",
	})

	PVCsDeletedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "pvcs_deleted_total",
		Help:      "Total number of PVCs successfully deleted",
	})

	PVCProvisioningErrorsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "pvc_provisioning_errors_total",
		Help:      "Total number of PVC provisioning errors",
	}, []string{"error_type"})

	PVCDeletionErrorsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "pvc_deletion_errors_total",
		Help:      "Total number of PVC deletion errors",
	}, []string{"error_type"})

	// Snapshot metrics
	SnapshotsCreatedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "snapshots_created_total",
		Help:      "Total number of snapshots successfully created",
	})

	SnapshotsDeletedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "snapshots_deleted_total",
		Help:      "Total number of snapshots successfully deleted",
	})

	SnapshotErrorsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "snapshot_errors_total",
		Help:      "Total number of snapshot errors",
	}, []string{"operation", "error_type"})

	RestoresFromSnapshotTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "restores_from_snapshot_total",
		Help:      "Total number of successful restores from snapshots",
	})

	// Operation duration histograms
	ProvisioningDurationSeconds = promauto.NewHistogram(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "provisioning_duration_seconds",
		Help:      "Duration of PVC provisioning operations in seconds",
		Buckets:   prometheus.ExponentialBuckets(0.1, 2, 10), // 0.1s to ~100s
	})

	DeletionDurationSeconds = promauto.NewHistogram(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "deletion_duration_seconds",
		Help:      "Duration of PVC deletion operations in seconds",
		Buckets:   prometheus.ExponentialBuckets(0.1, 2, 10),
	})

	SnapshotDurationSeconds = promauto.NewHistogram(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "snapshot_duration_seconds",
		Help:      "Duration of snapshot operations in seconds",
		Buckets:   prometheus.ExponentialBuckets(0.1, 2, 10),
	})

	// NAS connection metrics
	NASConnectionStatus = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace,
		Name:      "nas_connection_status",
		Help:      "NAS connection status (1 = connected, 0 = disconnected)",
	})

	NASOperationsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "nas_operations_total",
		Help:      "Total number of NAS operations",
	}, []string{"operation", "status"})

	// Current state gauges
	BoundPVCs = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace,
		Name:      "bound_pvcs",
		Help:      "Current number of bound PVCs managed by this provisioner",
	})

	ActiveSnapshots = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace,
		Name:      "active_snapshots",
		Help:      "Current number of active snapshots",
	})

	// Storage metrics
	StorageProvisionedBytes = promauto.NewGauge(prometheus.GaugeOpts{
		Namespace: namespace,
		Name:      "storage_provisioned_bytes",
		Help:      "Total storage provisioned in bytes",
	})
)
