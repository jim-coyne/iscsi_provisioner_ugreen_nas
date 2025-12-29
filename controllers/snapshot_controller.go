package controllers

import (
	"context"
	"fmt"
	"time"

	"github.com/jim-coyne/iscsi-nas-provisioner/pkg/nas"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

const (
	snapshotDriverName    = "iscsi-nas.storage.openshift.io"
	snapshotClassParamPVC = "csi.storage.k8s.io/snapshotter-secret-name"
)

var (
	volumeSnapshotGVR = schema.GroupVersionResource{
		Group:    "snapshot.storage.k8s.io",
		Version:  "v1",
		Resource: "volumesnapshots",
	}
	volumeSnapshotContentGVR = schema.GroupVersionResource{
		Group:    "snapshot.storage.k8s.io",
		Version:  "v1",
		Resource: "volumesnapshotcontents",
	}
	volumeSnapshotClassGVR = schema.GroupVersionResource{
		Group:    "snapshot.storage.k8s.io",
		Version:  "v1",
		Resource: "volumesnapshotclasses",
	}
)

// SnapshotController handles VolumeSnapshot operations
type SnapshotController struct {
	clientset       *kubernetes.Clientset
	dynamicClient   dynamic.Interface
	nasClient       *nas.Client
	provisionerName string
}

// NewSnapshotController creates a new snapshot controller
func NewSnapshotController(clientset *kubernetes.Clientset, dynamicClient dynamic.Interface, nasClient *nas.Client, provisionerName string) *SnapshotController {
	return &SnapshotController{
		clientset:       clientset,
		dynamicClient:   dynamicClient,
		nasClient:       nasClient,
		provisionerName: provisionerName,
	}
}

// Run starts the snapshot controller
func (c *SnapshotController) Run(ctx context.Context) {
	klog.Info("Starting Snapshot Controller")

	// Create VolumeSnapshotClass if it doesn't exist
	if err := c.ensureSnapshotClass(ctx); err != nil {
		klog.Errorf("Failed to create VolumeSnapshotClass: %v", err)
	}

	// Create dynamic informer factory
	factory := dynamicinformer.NewDynamicSharedInformerFactory(c.dynamicClient, time.Minute*10)

	// Watch VolumeSnapshots
	vsInformer := factory.ForResource(volumeSnapshotGVR).Informer()
	vsInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			c.handleVolumeSnapshot(ctx, obj.(*unstructured.Unstructured))
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			c.handleVolumeSnapshot(ctx, newObj.(*unstructured.Unstructured))
		},
		DeleteFunc: func(obj interface{}) {
			c.handleVolumeSnapshotDelete(ctx, obj)
		},
	})

	// Watch VolumeSnapshotContents for deletion
	vscInformer := factory.ForResource(volumeSnapshotContentGVR).Informer()
	vscInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		UpdateFunc: func(oldObj, newObj interface{}) {
			c.handleVolumeSnapshotContent(ctx, newObj.(*unstructured.Unstructured))
		},
		DeleteFunc: func(obj interface{}) {
			c.handleVolumeSnapshotContentDelete(ctx, obj)
		},
	})

	factory.Start(ctx.Done())
	factory.WaitForCacheSync(ctx.Done())

	klog.Info("Snapshot Controller started")
	<-ctx.Done()
	klog.Info("Snapshot Controller stopped")
}

func (c *SnapshotController) ensureSnapshotClass(ctx context.Context) error {
	snapshotClassName := "iscsi-nas-snapclass"

	// Check if already exists
	_, err := c.dynamicClient.Resource(volumeSnapshotClassGVR).Get(ctx, snapshotClassName, metav1.GetOptions{})
	if err == nil {
		klog.Infof("VolumeSnapshotClass %s already exists", snapshotClassName)
		return nil
	}
	if !errors.IsNotFound(err) {
		return err
	}

	// Create the VolumeSnapshotClass
	vsc := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snapshot.storage.k8s.io/v1",
			"kind":       "VolumeSnapshotClass",
			"metadata": map[string]interface{}{
				"name": snapshotClassName,
				"annotations": map[string]interface{}{
					"snapshot.storage.kubernetes.io/is-default-class": "true",
				},
			},
			"driver":         c.provisionerName,
			"deletionPolicy": "Delete",
		},
	}

	_, err = c.dynamicClient.Resource(volumeSnapshotClassGVR).Create(ctx, vsc, metav1.CreateOptions{})
	if err != nil {
		return fmt.Errorf("failed to create VolumeSnapshotClass: %v", err)
	}
	klog.Infof("Created VolumeSnapshotClass %s", snapshotClassName)
	return nil
}

func (c *SnapshotController) handleVolumeSnapshot(ctx context.Context, vs *unstructured.Unstructured) {
	name := vs.GetName()
	namespace := vs.GetNamespace()

	// Check if this is for our driver
	snapshotClassName, found, _ := unstructured.NestedString(vs.Object, "spec", "volumeSnapshotClassName")
	if !found || snapshotClassName == "" {
		return
	}

	// Get the VolumeSnapshotClass
	vsc, err := c.dynamicClient.Resource(volumeSnapshotClassGVR).Get(ctx, snapshotClassName, metav1.GetOptions{})
	if err != nil {
		return
	}

	driver, _, _ := unstructured.NestedString(vsc.Object, "driver")
	if driver != c.provisionerName {
		return
	}

	// Check if already processed (has boundVolumeSnapshotContentName)
	boundContent, found, _ := unstructured.NestedString(vs.Object, "status", "boundVolumeSnapshotContentName")
	if found && boundContent != "" {
		// Already processed - but check if readyToUse is incorrect and fix it
		readyToUse, _, _ := unstructured.NestedBool(vs.Object, "status", "readyToUse")
		if !readyToUse {
			// CSI controller set it to false, we need to fix it
			c.fixSnapshotStatus(ctx, vs, boundContent)
		}
		return
	}

	// Get source PVC
	pvcName, found, _ := unstructured.NestedString(vs.Object, "spec", "source", "persistentVolumeClaimName")
	if !found || pvcName == "" {
		klog.Warningf("VolumeSnapshot %s/%s has no source PVC", namespace, name)
		return
	}

	klog.Infof("Processing VolumeSnapshot %s/%s for PVC %s", namespace, name, pvcName)

	// Get the PVC
	pvc, err := c.clientset.CoreV1().PersistentVolumeClaims(namespace).Get(ctx, pvcName, metav1.GetOptions{})
	if err != nil {
		klog.Errorf("Failed to get PVC %s/%s: %v", namespace, pvcName, err)
		return
	}

	// Get the PV name
	pvName := pvc.Spec.VolumeName
	if pvName == "" {
		klog.Warningf("PVC %s/%s is not bound", namespace, pvcName)
		return
	}

	// Verify it's our storage class
	if pvc.Spec.StorageClassName == nil || *pvc.Spec.StorageClassName != "iscsi-nas" {
		klog.V(4).Infof("PVC %s/%s is not using iscsi-nas storage class", namespace, pvcName)
		return
	}

	// Check if VolumeSnapshotContent already exists
	contentName := fmt.Sprintf("snapcontent-%s", vs.GetUID())
	existingContent, err := c.dynamicClient.Resource(volumeSnapshotContentGVR).Get(ctx, contentName, metav1.GetOptions{})
	if err == nil && existingContent != nil {
		// Content already exists, check if status needs to be updated
		readyToUse, found, _ := unstructured.NestedBool(existingContent.Object, "status", "readyToUse")
		if !found || !readyToUse {
			// Update status if not ready
			snapshotID := fmt.Sprintf("snap-%s", vs.GetUID())
			existingContent.Object["status"] = map[string]interface{}{
				"snapshotHandle": snapshotID,
				"creationTime":   time.Now().UnixNano(),
				"restoreSize":    int64(0),
				"readyToUse":     true,
			}
			_, err = c.dynamicClient.Resource(volumeSnapshotContentGVR).UpdateStatus(ctx, existingContent, metav1.UpdateOptions{})
			if err != nil {
				klog.Errorf("Failed to update VolumeSnapshotContent status: %v", err)
			} else {
				klog.Infof("Updated status for existing VolumeSnapshotContent %s", contentName)
			}
		}
		return
	}

	// Create snapshot on NAS
	snapshotID := fmt.Sprintf("snap-%s", vs.GetUID())
	snapshotInfo, err := c.nasClient.CreateSnapshot(pvName, snapshotID)
	if err != nil {
		klog.Errorf("Failed to create snapshot for %s/%s: %v", namespace, name, err)
		c.updateSnapshotError(ctx, vs, err.Error())
		return
	}

	// Create VolumeSnapshotContent using volumeHandle (not snapshotHandle) so CSI controller treats it as dynamic
	now := metav1.Now()
	vscontent := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "snapshot.storage.k8s.io/v1",
			"kind":       "VolumeSnapshotContent",
			"metadata": map[string]interface{}{
				"name": contentName,
				"annotations": map[string]interface{}{
					"iscsi-nas.storage.openshift.io/snapshot-id": snapshotID,
				},
			},
			"spec": map[string]interface{}{
				"deletionPolicy":          "Delete",
				"driver":                  c.provisionerName,
				"sourceVolumeMode":        "Filesystem",
				"source": map[string]interface{}{
					// Use volumeHandle instead of snapshotHandle to indicate dynamic provisioning
					"volumeHandle": pvName,
				},
				"volumeSnapshotClassName": snapshotClassName,
				"volumeSnapshotRef": map[string]interface{}{
					"name":      name,
					"namespace": namespace,
					"uid":       string(vs.GetUID()),
				},
			},
		},
	}

	_, err = c.dynamicClient.Resource(volumeSnapshotContentGVR).Create(ctx, vscontent, metav1.CreateOptions{})
	if err != nil && !errors.IsAlreadyExists(err) {
		klog.Errorf("Failed to create VolumeSnapshotContent: %v", err)
		return
	}

	// Update VolumeSnapshotContent status separately (CSI snapshot controller looks at this)
	vscontent, err = c.dynamicClient.Resource(volumeSnapshotContentGVR).Get(ctx, contentName, metav1.GetOptions{})
	if err != nil {
		klog.Errorf("Failed to get VolumeSnapshotContent for status update: %v", err)
		return
	}
	vscontent.Object["status"] = map[string]interface{}{
		"snapshotHandle": snapshotID,
		"creationTime":   now.UnixNano(),
		"restoreSize":    snapshotInfo.SizeBytes,
		"readyToUse":     true,
	}
	_, err = c.dynamicClient.Resource(volumeSnapshotContentGVR).UpdateStatus(ctx, vscontent, metav1.UpdateOptions{})
	if err != nil && !errors.IsAlreadyExists(err) {
		klog.Errorf("Failed to create VolumeSnapshotContent: %v", err)
		return
	}

	// Update VolumeSnapshot status - refetch to avoid conflicts
	latestVS, err := c.dynamicClient.Resource(volumeSnapshotGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		klog.Errorf("Failed to refetch VolumeSnapshot: %v", err)
		return
	}

	readyToUse := true
	latestVS.Object["status"] = map[string]interface{}{
		"boundVolumeSnapshotContentName": contentName,
		"creationTime":                   now.Format(time.RFC3339),
		"readyToUse":                     readyToUse,
		"restoreSize":                    resource.NewQuantity(snapshotInfo.SizeBytes, resource.BinarySI).String(),
	}

	_, err = c.dynamicClient.Resource(volumeSnapshotGVR).Namespace(namespace).UpdateStatus(ctx, latestVS, metav1.UpdateOptions{})
	if err != nil {
		klog.Errorf("Failed to update VolumeSnapshot status: %v", err)
		return
	}

	klog.Infof("Successfully created snapshot %s for VolumeSnapshot %s/%s", snapshotID, namespace, name)
}

func (c *SnapshotController) updateSnapshotError(ctx context.Context, vs *unstructured.Unstructured, errMsg string) {
	vs.Object["status"] = map[string]interface{}{
		"error": map[string]interface{}{
			"message": errMsg,
		},
		"readyToUse": false,
	}
	c.dynamicClient.Resource(volumeSnapshotGVR).Namespace(vs.GetNamespace()).UpdateStatus(ctx, vs, metav1.UpdateOptions{})
}

// fixSnapshotStatus corrects the readyToUse status when the CSI controller sets it incorrectly
func (c *SnapshotController) fixSnapshotStatus(ctx context.Context, vs *unstructured.Unstructured, contentName string) {
	namespace := vs.GetNamespace()
	name := vs.GetName()

	// Refetch latest version
	latestVS, err := c.dynamicClient.Resource(volumeSnapshotGVR).Namespace(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return
	}

	// Get the VolumeSnapshotContent to get the size info
	vsc, err := c.dynamicClient.Resource(volumeSnapshotContentGVR).Get(ctx, contentName, metav1.GetOptions{})
	if err != nil {
		return
	}

	restoreSize, _, _ := unstructured.NestedInt64(vsc.Object, "status", "restoreSize")
	creationTime, _, _ := unstructured.NestedInt64(vsc.Object, "status", "creationTime")

	// Update status to be ready
	latestVS.Object["status"] = map[string]interface{}{
		"boundVolumeSnapshotContentName": contentName,
		"creationTime":                   time.Unix(0, creationTime).Format(time.RFC3339),
		"readyToUse":                     true,
		"restoreSize":                    resource.NewQuantity(restoreSize, resource.BinarySI).String(),
	}

	_, err = c.dynamicClient.Resource(volumeSnapshotGVR).Namespace(namespace).UpdateStatus(ctx, latestVS, metav1.UpdateOptions{})
	if err != nil {
		klog.V(4).Infof("Failed to fix VolumeSnapshot status (will retry): %v", err)
	} else {
		klog.Infof("Fixed VolumeSnapshot %s/%s status to readyToUse=true", namespace, name)
	}
}

func (c *SnapshotController) handleVolumeSnapshotDelete(ctx context.Context, obj interface{}) {
	vs, ok := obj.(*unstructured.Unstructured)
	if !ok {
		tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
		if !ok {
			return
		}
		vs, ok = tombstone.Obj.(*unstructured.Unstructured)
		if !ok {
			return
		}
	}

	klog.Infof("VolumeSnapshot %s/%s deleted", vs.GetNamespace(), vs.GetName())
}

func (c *SnapshotController) handleVolumeSnapshotContent(ctx context.Context, vsc *unstructured.Unstructured) {
	// Check if being deleted
	if vsc.GetDeletionTimestamp() == nil {
		return
	}

	// Check if this is our content
	driver, _, _ := unstructured.NestedString(vsc.Object, "spec", "driver")
	if driver != c.provisionerName {
		return
	}

	// Get snapshot handle from annotation or status
	annotations := vsc.GetAnnotations()
	snapshotHandle := ""
	if annotations != nil {
		snapshotHandle = annotations["iscsi-nas.storage.openshift.io/snapshot-id"]
	}
	if snapshotHandle == "" {
		// Try status.snapshotHandle as fallback
		snapshotHandle, _, _ = unstructured.NestedString(vsc.Object, "status", "snapshotHandle")
	}
	if snapshotHandle == "" {
		// Try old location as fallback
		snapshotHandle, _, _ = unstructured.NestedString(vsc.Object, "spec", "source", "snapshotHandle")
	}
	if snapshotHandle == "" {
		klog.Warningf("VolumeSnapshotContent %s has no snapshot handle", vsc.GetName())
		return
	}

	klog.Infof("Cleaning up snapshot %s for VolumeSnapshotContent %s", snapshotHandle, vsc.GetName())

	// Delete snapshot from NAS
	if err := c.nasClient.DeleteSnapshot(snapshotHandle); err != nil {
		klog.Errorf("Failed to delete snapshot %s: %v", snapshotHandle, err)
		return
	}

	// Remove finalizer if present
	finalizers := vsc.GetFinalizers()
	newFinalizers := make([]string, 0)
	for _, f := range finalizers {
		if f != "snapshot.storage.kubernetes.io/volumesnapshotcontent-bound-protection" {
			newFinalizers = append(newFinalizers, f)
		}
	}
	if len(newFinalizers) != len(finalizers) {
		vsc.SetFinalizers(newFinalizers)
		c.dynamicClient.Resource(volumeSnapshotContentGVR).Update(ctx, vsc, metav1.UpdateOptions{})
	}
}

func (c *SnapshotController) handleVolumeSnapshotContentDelete(ctx context.Context, obj interface{}) {
	vsc, ok := obj.(*unstructured.Unstructured)
	if !ok {
		tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
		if !ok {
			return
		}
		vsc, ok = tombstone.Obj.(*unstructured.Unstructured)
		if !ok {
			return
		}
	}

	klog.Infof("VolumeSnapshotContent %s deleted", vsc.GetName())
}

// HandleRestoreFromSnapshot provisions a new PV from a snapshot
func (c *SnapshotController) HandleRestoreFromSnapshot(ctx context.Context, pvc *corev1.PersistentVolumeClaim, sc *storagev1.StorageClass) (*corev1.PersistentVolume, error) {
	// Get the VolumeSnapshot reference
	if pvc.Spec.DataSource == nil {
		return nil, fmt.Errorf("PVC has no dataSource")
	}

	if pvc.Spec.DataSource.Kind != "VolumeSnapshot" {
		return nil, fmt.Errorf("dataSource is not a VolumeSnapshot")
	}

	snapshotName := pvc.Spec.DataSource.Name
	snapshotNamespace := pvc.Namespace

	// Get the VolumeSnapshot
	vs, err := c.dynamicClient.Resource(volumeSnapshotGVR).Namespace(snapshotNamespace).Get(ctx, snapshotName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get VolumeSnapshot: %v", err)
	}

	// Get the snapshot content
	contentName, found, _ := unstructured.NestedString(vs.Object, "status", "boundVolumeSnapshotContentName")
	if !found || contentName == "" {
		return nil, fmt.Errorf("VolumeSnapshot not ready")
	}

	vsc, err := c.dynamicClient.Resource(volumeSnapshotContentGVR).Get(ctx, contentName, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("failed to get VolumeSnapshotContent: %v", err)
	}

	// Get snapshot handle from annotation, status, or old location
	snapshotHandle := ""
	annotations := vsc.GetAnnotations()
	if annotations != nil {
		snapshotHandle = annotations["iscsi-nas.storage.openshift.io/snapshot-id"]
	}
	if snapshotHandle == "" {
		snapshotHandle, _, _ = unstructured.NestedString(vsc.Object, "status", "snapshotHandle")
	}
	if snapshotHandle == "" {
		snapshotHandle, _, _ = unstructured.NestedString(vsc.Object, "spec", "source", "snapshotHandle")
	}
	if snapshotHandle == "" {
		return nil, fmt.Errorf("snapshot handle not found")
	}

	// Generate new PV name
	pvName := "pvc-" + string(pvc.UID)

	// Get requested size
	requestedSize := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	sizeBytes := requestedSize.Value()
	sizeGiB := sizeBytes / (1024 * 1024 * 1024)
	if sizeGiB < 1 {
		sizeGiB = 1
	}

	// Restore from snapshot
	lunInfo, err := c.nasClient.RestoreSnapshot(snapshotHandle, pvName, sizeGiB)
	if err != nil {
		return nil, fmt.Errorf("failed to restore snapshot: %v", err)
	}

	// Get filesystem type
	fsType := "ext4"
	if sc.Parameters != nil {
		if ft, ok := sc.Parameters["fsType"]; ok {
			fsType = ft
		}
	}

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
				"iscsi-nas.storage/from-snapshot": snapshotHandle,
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
					TargetPortal:    lunInfo.Portal,
					IQN:             lunInfo.TargetIQN,
					Lun:             lunInfo.LunID,
					FSType:          fsType,
					ReadOnly:        false,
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

	// Add finalizer
	pv.Finalizers = []string{"iscsi-nas.storage.openshift.io/cleanup"}

	return pv, nil
}
