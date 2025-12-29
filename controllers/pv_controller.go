package controllers

import (
	"context"
	"strings"
	"time"

	"github.com/jim-coyne/iscsi-nas-provisioner/pkg/nas"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"
	"k8s.io/klog/v2"
)

const (
	finalizerName = "iscsi-nas.storage.openshift.io/cleanup"
)

// PVController watches for PV deletion and cleans up iSCSI LUNs
type PVController struct {
	clientset       *kubernetes.Clientset
	nasClient       *nas.Client
	provisionerName string
	informerFactory informers.SharedInformerFactory
}

// NewPVController creates a new PV controller
func NewPVController(clientset *kubernetes.Clientset, nasClient *nas.Client, provisionerName string) *PVController {
	return &PVController{
		clientset:       clientset,
		nasClient:       nasClient,
		provisionerName: provisionerName,
	}
}

// Run starts the PV controller
func (c *PVController) Run(ctx context.Context) {
	klog.Info("Starting PV Controller")

	// Create informer factory
	c.informerFactory = informers.NewSharedInformerFactory(c.clientset, time.Minute*10)

	// Get PV informer
	pvInformer := c.informerFactory.Core().V1().PersistentVolumes().Informer()

	// Add event handlers
	pvInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			pv := obj.(*corev1.PersistentVolume)
			c.handlePV(ctx, pv)
		},
		UpdateFunc: func(oldObj, newObj interface{}) {
			pv := newObj.(*corev1.PersistentVolume)
			c.handlePV(ctx, pv)
		},
		DeleteFunc: func(obj interface{}) {
			pv, ok := obj.(*corev1.PersistentVolume)
			if !ok {
				tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
				if !ok {
					klog.Errorf("Error decoding object, invalid type")
					return
				}
				pv, ok = tombstone.Obj.(*corev1.PersistentVolume)
				if !ok {
					klog.Errorf("Error decoding object tombstone, invalid type")
					return
				}
			}
			klog.Infof("PV %s deleted", pv.Name)
		},
	})

	// Start informers
	c.informerFactory.Start(ctx.Done())
	c.informerFactory.WaitForCacheSync(ctx.Done())

	klog.Info("PV Controller started")
	<-ctx.Done()
	klog.Info("PV Controller stopped")
}

func (c *PVController) handlePV(ctx context.Context, pv *corev1.PersistentVolume) {
	// Check if this is our PV
	if pv.Annotations == nil {
		return
	}
	provisioner, ok := pv.Annotations["pv.kubernetes.io/provisioned-by"]
	if !ok || provisioner != c.provisionerName {
		return
	}

	// Check if PV is Released with Delete reclaim policy - need to delete it
	if pv.DeletionTimestamp == nil && pv.Status.Phase == corev1.VolumeReleased {
		if pv.Spec.PersistentVolumeReclaimPolicy == corev1.PersistentVolumeReclaimDelete {
			klog.Infof("PV %s is Released with Delete policy, initiating deletion", pv.Name)
			if err := c.clientset.CoreV1().PersistentVolumes().Delete(ctx, pv.Name, metav1.DeleteOptions{}); err != nil {
				if !errors.IsNotFound(err) {
					klog.Errorf("Failed to delete Released PV %s: %v", pv.Name, err)
				}
			}
			return
		}
	}

	// Check if PV is being deleted
	if pv.DeletionTimestamp == nil {
		// Ensure finalizer is present
		if !containsFinalizer(pv.Finalizers, finalizerName) {
			c.addFinalizer(ctx, pv)
		}
		return
	}

	// PV is being deleted - check if we need to clean up
	if !containsFinalizer(pv.Finalizers, finalizerName) {
		return
	}

	klog.Infof("Cleaning up LUN for PV %s", pv.Name)

	// Delete LUN from NAS (ignore "not found" errors)
	if err := c.nasClient.DeleteLUN(pv.Name); err != nil {
		// If LUN doesn't exist, that's fine - just remove finalizer
		if !strings.Contains(err.Error(), "does not exist") && !strings.Contains(err.Error(), "No such file") {
			klog.Errorf("Failed to delete LUN for PV %s: %v", pv.Name, err)
			// Don't remove finalizer if cleanup failed
			return
		}
		klog.Infof("LUN for PV %s already deleted or doesn't exist", pv.Name)
	} else {
		klog.Infof("Successfully cleaned up LUN for PV %s", pv.Name)
	}

	// Remove finalizer
	c.removeFinalizer(ctx, pv)
}

func (c *PVController) addFinalizer(ctx context.Context, pv *corev1.PersistentVolume) {
	pvCopy := pv.DeepCopy()
	pvCopy.Finalizers = append(pvCopy.Finalizers, finalizerName)

	_, err := c.clientset.CoreV1().PersistentVolumes().Update(ctx, pvCopy, metav1.UpdateOptions{})
	if err != nil {
		if !errors.IsConflict(err) {
			klog.Errorf("Failed to add finalizer to PV %s: %v", pv.Name, err)
		}
	}
}

func (c *PVController) removeFinalizer(ctx context.Context, pv *corev1.PersistentVolume) {
	pvCopy := pv.DeepCopy()
	pvCopy.Finalizers = removeFinalizer(pvCopy.Finalizers, finalizerName)

	_, err := c.clientset.CoreV1().PersistentVolumes().Update(ctx, pvCopy, metav1.UpdateOptions{})
	if err != nil {
		if !errors.IsConflict(err) {
			klog.Errorf("Failed to remove finalizer from PV %s: %v", pv.Name, err)
		}
	} else {
		klog.Infof("Removed finalizer from PV %s", pv.Name)
	}
}

func containsFinalizer(finalizers []string, finalizer string) bool {
	for _, f := range finalizers {
		if f == finalizer {
			return true
		}
	}
	return false
}

func removeFinalizer(finalizers []string, finalizer string) []string {
	result := make([]string, 0, len(finalizers))
	for _, f := range finalizers {
		if f != finalizer {
			result = append(result, f)
		}
	}
	return result
}
