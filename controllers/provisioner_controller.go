package controllers

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jim-coyne/iscsi-nas-provisioner/pkg/nas"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

const (
	annStorageProvisioner = "volume.kubernetes.io/storage-provisioner"
	annSelectedNode       = "volume.kubernetes.io/selected-node"
)

// ProvisionerController watches for PVC creation and provisions iSCSI volumes
type ProvisionerController struct {
	clientset          *kubernetes.Clientset
	nasClient          *nas.Client
	provisionerName    string
	informerFactory    informers.SharedInformerFactory
	snapshotController *SnapshotController
}

// NewProvisionerController creates a new provisioner controller
func NewProvisionerController(clientset *kubernetes.Clientset, nasClient *nas.Client, provisionerName string) *ProvisionerController {
	return &ProvisionerController{
		clientset:       clientset,
		nasClient:       nasClient,
		provisionerName: provisionerName,
	}
}

// SetSnapshotController sets the snapshot controller reference for restore operations
func (c *ProvisionerController) SetSnapshotController(sc *SnapshotController) {
	c.snapshotController = sc
}

// Run starts the provisioner controller
func (c *ProvisionerController) Run(ctx context.Context) {
	klog.Info("Starting Provisioner Controller")

	// Create informer factory
	c.informerFactory = informers.NewSharedInformerFactory(c.clientset, time.Minute*10)

	// Get PVC informer
	pvcInformer := c.informerFactory.Core().V1().PersistentVolumeClaims().Informer()

	// Add event handlers
	pvcInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			pvc := obj.(*corev1.PersistentVolumeClaim)
			c.handlePVC(ctx, pvc)
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			pvc := newObj.(*corev1.PersistentVolumeClaim)
			c.handlePVC(ctx, pvc)
		},
	})

	// Start informers
	c.informerFactory.Start(ctx.Done())
	c.informerFactory.WaitForCacheSync(ctx.Done())

	klog.Info("Provisioner Controller started")
	<-ctx.Done()
	klog.Info("Provisioner Controller stopped")
}

func (c *ProvisionerController) handlePVC(ctx context.Context, pvc *corev1.PersistentVolumeClaim) {
	// Skip if already bound or not pending
	if pvc.Status.Phase != corev1.ClaimPending {
		return
	}

	// Skip if already has a volume name (being bound)
	if pvc.Spec.VolumeName != "" {
		return
	}

	// Skip if no storage class specified
	if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName == "" {
		return
	}

	// Check if PV already exists for this PVC
	pvName := "pvc-" + string(pvc.UID)
	existingPV, err := c.clientset.CoreV1().PersistentVolumes().Get(ctx, pvName, metav1.GetOptions{})
	if err == nil && existingPV != nil {
		return // PV already exists, skip
	}

	// Get storage class
	sc, err := c.clientset.StorageV1().StorageClasses().Get(ctx, *pvc.Spec.StorageClassName, metav1.GetOptions{})
	if err != nil {
		if !errors.IsNotFound(err) {
			klog.Errorf("Failed to get StorageClass %s: %v", *pvc.Spec.StorageClassName, err)
		}
		return
	}

	// Check if this provisioner should handle this PVC
	if sc.Provisioner != c.provisionerName {
		return
	}

	klog.Infof("Provisioning volume for PVC %s/%s", pvc.Namespace, pvc.Name)

	// Provision the volume
	if err := c.provisionVolume(ctx, pvc, sc); err != nil {
		klog.Errorf("Failed to provision volume for PVC %s/%s: %v", pvc.Namespace, pvc.Name, err)
		c.recordEvent(pvc, corev1.EventTypeWarning, "ProvisioningFailed", err.Error())
		return
	}

	klog.Infof("Successfully provisioned volume for PVC %s/%s", pvc.Namespace, pvc.Name)
	c.recordEvent(pvc, corev1.EventTypeNormal, "ProvisioningSucceeded", "Successfully provisioned volume")
}

func (c *ProvisionerController) provisionVolume(ctx context.Context, pvc *corev1.PersistentVolumeClaim, sc *storagev1.StorageClass) error {
	// Check if this is a restore from snapshot
	if pvc.Spec.DataSource != nil && pvc.Spec.DataSource.Kind == "VolumeSnapshot" {
		if c.snapshotController == nil {
			return fmt.Errorf("snapshot controller not available")
		}
		klog.Infof("Restoring PVC %s/%s from VolumeSnapshot %s", pvc.Namespace, pvc.Name, pvc.Spec.DataSource.Name)
		pv, err := c.snapshotController.HandleRestoreFromSnapshot(ctx, pvc, sc)
		if err != nil {
			return fmt.Errorf("failed to restore from snapshot: %v", err)
		}
		return c.createAndBindPV(ctx, pvc, pv)
	}

	// Generate PV name
	pvName := "pvc-" + string(pvc.UID)

	// Get requested size
	requestedSize := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	sizeBytes := requestedSize.Value()
	sizeGiB := sizeBytes / (1024 * 1024 * 1024)
	if sizeGiB < 1 {
		sizeGiB = 1
	}

	// Get filesystem type from StorageClass parameters
	fsType := "ext4"
	if sc.Parameters != nil {
		if ft, ok := sc.Parameters["fsType"]; ok {
			fsType = ft
		}
	}

	// Create LUN on NAS
	lunInfo, err := c.nasClient.CreateLUN(pvName, sizeGiB)
	if err != nil {
		return fmt.Errorf("failed to create LUN on NAS: %v", err)
	}

	klog.Infof("Created LUN: target=%s, lun=%d, portal=%s", lunInfo.TargetIQN, lunInfo.LunID, lunInfo.Portal)

	// Determine volume mode (default to Filesystem if not specified)
	volumeMode := corev1.PersistentVolumeFilesystem
	if pvc.Spec.VolumeMode != nil {
		volumeMode = *pvc.Spec.VolumeMode
	}

	// Create PersistentVolume
	pv := &corev1.PersistentVolume{
		ObjectMeta: metav1.ObjectMeta{
			Name: pvName,
			Annotations: map[string]string{
				"pv.kubernetes.io/provisioned-by": c.provisionerName,
				"iscsi-nas.storage/lun-path":      lunInfo.LunPath,
			},
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "iscsi-nas-provisioner",
			},
		},
		Spec: corev1.PersistentVolumeSpec{
			Capacity: corev1.ResourceList{
				corev1.ResourceStorage: *resource.NewQuantity(sizeGiB*1024*1024*1024, resource.BinarySI),
			},
			AccessModes:                   pvc.Spec.AccessModes,
			PersistentVolumeReclaimPolicy: *sc.ReclaimPolicy,
			StorageClassName:              *pvc.Spec.StorageClassName,
			VolumeMode:                    &volumeMode,
			PersistentVolumeSource: corev1.PersistentVolumeSource{
				ISCSI: &corev1.ISCSIPersistentVolumeSource{
					TargetPortal:   lunInfo.Portal,
					IQN:            lunInfo.TargetIQN,
					Lun:            lunInfo.LunID,
					FSType:         fsType,
					ReadOnly:       false,
					SessionCHAPAuth: false,
				},
			},
			ClaimRef: &corev1.ObjectReference{
				Kind:       "PersistentVolumeClaim",
				Namespace:  pvc.Namespace,
				Name:       pvc.Name,
				UID:        pvc.UID,
				APIVersion: "v1",
			},
		},
	}

	// Add finalizer for cleanup
	pv.Finalizers = []string{"iscsi-nas.storage.openshift.io/cleanup"}

	// Create the PV
	_, err = c.clientset.CoreV1().PersistentVolumes().Create(ctx, pv, metav1.CreateOptions{})
	if err != nil {
		// If PV creation fails, clean up the LUN
		if deleteErr := c.nasClient.DeleteLUN(pvName); deleteErr != nil {
			klog.Errorf("Failed to clean up LUN after PV creation failure: %v", deleteErr)
		}
		return fmt.Errorf("failed to create PersistentVolume: %v", err)
	}

	// Update PVC with volumeName to complete the binding
	// Use retry with fresh PVC fetch to handle concurrent modifications
	if err := c.bindPVCToPV(ctx, pvc.Namespace, pvc.Name, pvName); err != nil {
		klog.Warningf("Failed to bind PVC %s/%s to PV %s: %v", pvc.Namespace, pvc.Name, pvName, err)
		// Don't return error - the PV was created successfully, binding will be retried
	}

	return nil
}

// bindPVCToPV updates the PVC's spec.volumeName with retries to handle concurrent modifications
func (c *ProvisionerController) bindPVCToPV(ctx context.Context, namespace, name, pvName string) error {
	maxRetries := 5
	for i := 0; i < maxRetries; i++ {
		// Always fetch the latest version of the PVC
		currentPVC, err := c.clientset.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("failed to get PVC: %v", err)
		}

		// Check if already bound
		if currentPVC.Spec.VolumeName != "" {
			if currentPVC.Spec.VolumeName == pvName {
				klog.Infof("PVC %s/%s already bound to PV %s", namespace, name, pvName)
				return nil
			}
			return fmt.Errorf("PVC already bound to different PV: %s", currentPVC.Spec.VolumeName)
		}

		// Update with the PV name
		currentPVC.Spec.VolumeName = pvName
		_, err = c.clientset.CoreV1().PersistentVolumeClaims(namespace).Update(ctx, currentPVC, metav1.UpdateOptions{})
		if err == nil {
			klog.Infof("Successfully bound PVC %s/%s to PV %s", namespace, name, pvName)
			return nil
		}

		if errors.IsConflict(err) {
			klog.V(4).Infof("Conflict updating PVC %s/%s, retrying (%d/%d)", namespace, name, i+1, maxRetries)
			time.Sleep(time.Millisecond * 100 * time.Duration(i+1)) // Exponential backoff
			continue
		}
		return fmt.Errorf("failed to update PVC: %v", err)
	}
	return fmt.Errorf("failed to bind PVC after %d retries", maxRetries)
}

// createAndBindPV creates a PV and binds it to the PVC - used for snapshot restore
func (c *ProvisionerController) createAndBindPV(ctx context.Context, pvc *corev1.PersistentVolumeClaim, pv *corev1.PersistentVolume) error {
	// Create the PV
	_, err := c.clientset.CoreV1().PersistentVolumes().Create(ctx, pv, metav1.CreateOptions{})
	if err != nil {
		if !errors.IsAlreadyExists(err) {
			return fmt.Errorf("failed to create PersistentVolume: %v", err)
		}
		klog.Infof("PV %s already exists", pv.Name)
	}

	// Bind PVC to PV
	if err := c.bindPVCToPV(ctx, pvc.Namespace, pvc.Name, pv.Name); err != nil {
		klog.Warningf("Failed to bind PVC %s/%s to PV %s: %v", pvc.Namespace, pvc.Name, pv.Name, err)
	}

	return nil
}

func (c *ProvisionerController) recordEvent(pvc *corev1.PersistentVolumeClaim, eventType, reason, message string) {
	_, err := c.clientset.CoreV1().Events(pvc.Namespace).Create(context.Background(), &corev1.Event{
		ObjectMeta: metav1.ObjectMeta{
			Name:      fmt.Sprintf("%s.%s", pvc.Name, uuid.New().String()[:8]),
			Namespace: pvc.Namespace,
		},
		InvolvedObject: corev1.ObjectReference{
			Kind:       "PersistentVolumeClaim",
			Namespace:  pvc.Namespace,
			Name:       pvc.Name,
			UID:        pvc.UID,
			APIVersion: "v1",
		},
		Reason:  reason,
		Message: message,
		Type:    eventType,
		Source: corev1.EventSource{
			Component: "iscsi-nas-provisioner",
		},
		FirstTimestamp: metav1.Now(),
		LastTimestamp:  metav1.Now(),
		Count:          1,
	}, metav1.CreateOptions{})
	if err != nil {
		klog.Errorf("Failed to record event: %v", err)
	}
}
