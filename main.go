package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jim-coyne/iscsi-nas-provisioner/controllers"
	"github.com/jim-coyne/iscsi-nas-provisioner/pkg/nas"
	_ "github.com/jim-coyne/iscsi-nas-provisioner/pkg/metrics" // Register metrics
	"github.com/prometheus/client_golang/prometheus/promhttp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
	"k8s.io/klog/v2"
)

var (
	provisionerName = getEnv("PROVISIONER_NAME", "iscsi-nas.storage.openshift.io")
	enableLeaderElection = getEnv("ENABLE_LEADER_ELECTION", "true") == "true"
	leaderElectionNamespace = getEnv("LEADER_ELECTION_NAMESPACE", "iscsi-provisioner")
	podName = getEnv("POD_NAME", "iscsi-provisioner")
)

func main() {
	klog.InitFlags(nil)
	flag.Parse()

	klog.Info("Starting iSCSI NAS Provisioner")
	klog.Infof("Provisioner name: %s", provisionerName)

	// Create Kubernetes client
	config, err := getConfig()
	if err != nil {
		klog.Fatalf("Failed to get Kubernetes config: %v", err)
	}

	clientset, err := kubernetes.NewForConfig(config)
	if err != nil {
		klog.Fatalf("Failed to create Kubernetes client: %v", err)
	}

	// Create dynamic client for snapshot CRDs
	dynamicClient, err := dynamic.NewForConfig(config)
	if err != nil {
		klog.Fatalf("Failed to create dynamic client: %v", err)
	}

	// Create NAS client
	nasClient, err := createNASClient()
	if err != nil {
		klog.Fatalf("Failed to create NAS client: %v", err)
	}

	// Create controllers
	provisionerController := controllers.NewProvisionerController(clientset, nasClient, provisionerName)
	pvController := controllers.NewPVController(clientset, nasClient, provisionerName)
	snapshotController := controllers.NewSnapshotController(clientset, dynamicClient, nasClient, provisionerName)

	// Wire up snapshot controller for restore operations
	provisionerController.SetSnapshotController(snapshotController)

	// Start health server
	go startHealthServer()

	// Setup context for graceful shutdown
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Handle signals
	signalChan := make(chan os.Signal, 1)
	signal.Notify(signalChan, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-signalChan
		klog.Info("Received shutdown signal")
		cancel()
	}()

	// Run with or without leader election
	if enableLeaderElection {
		runWithLeaderElection(ctx, clientset, provisionerController, pvController, snapshotController)
	} else {
		runControllers(ctx, provisionerController, pvController, snapshotController)
	}
}

func getConfig() (*rest.Config, error) {
	// Try in-cluster config first
	config, err := rest.InClusterConfig()
	if err == nil {
		return config, nil
	}

	// Fall back to kubeconfig
	kubeconfig := os.Getenv("KUBECONFIG")
	if kubeconfig == "" {
		kubeconfig = os.Getenv("HOME") + "/.kube/config"
	}
	return clientcmd.BuildConfigFromFlags("", kubeconfig)
}

func createNASClient() (*nas.Client, error) {
	host := os.Getenv("NAS_HOST")
	user := os.Getenv("NAS_USER")
	privateKey := os.Getenv("NAS_PRIVATE_KEY")
	password := os.Getenv("NAS_PASSWORD")
	iqn := os.Getenv("NAS_IQN")

	if host == "" || user == "" {
		return nil, fmt.Errorf("NAS_HOST and NAS_USER environment variables are required")
	}

	if iqn == "" {
		return nil, fmt.Errorf("NAS_IQN environment variable is required (e.g., iqn.2025-12.local.nas)")
	}

	if privateKey != "" {
		return nas.NewClientWithKey(host, user, privateKey, iqn)
	} else if password != "" {
		return nas.NewClientWithPassword(host, user, password, iqn)
	}
	return nil, fmt.Errorf("either NAS_PRIVATE_KEY or NAS_PASSWORD must be provided")
}

func runWithLeaderElection(ctx context.Context, clientset *kubernetes.Clientset, 
	provisionerController *controllers.ProvisionerController, 
	pvController *controllers.PVController,
	snapshotController *controllers.SnapshotController) {
	
	klog.Info("Leader election enabled")

	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{
			Name:      "iscsi-provisioner-leader",
			Namespace: leaderElectionNamespace,
		},
		Client: clientset.CoordinationV1(),
		LockConfig: resourcelock.ResourceLockConfig{
			Identity: podName,
		},
	}

	leaderelection.RunOrDie(ctx, leaderelection.LeaderElectionConfig{
		Lock:            lock,
		ReleaseOnCancel: true,
		LeaseDuration:   15 * time.Second,
		RenewDeadline:   10 * time.Second,
		RetryPeriod:     2 * time.Second,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(ctx context.Context) {
				klog.Info("Became leader, starting controllers")
				runControllers(ctx, provisionerController, pvController, snapshotController)
			},
			OnStoppedLeading: func() {
				klog.Info("Lost leadership, stopping")
				os.Exit(0)
			},
			OnNewLeader: func(identity string) {
				if identity != podName {
					klog.Infof("New leader elected: %s", identity)
				}
			},
		},
	})
}

func runControllers(ctx context.Context, 
	provisionerController *controllers.ProvisionerController, 
	pvController *controllers.PVController,
	snapshotController *controllers.SnapshotController) {
	
	go provisionerController.Run(ctx)
	go pvController.Run(ctx)
	go snapshotController.Run(ctx)

	<-ctx.Done()
	klog.Info("Controllers stopped")
}

func startHealthServer() {
	// Metrics server on port 8080 using Prometheus handler
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.Handler())
	go func() {
		klog.Info("Starting metrics server on :8080")
		if err := http.ListenAndServe(":8080", metricsMux); err != nil {
			klog.Errorf("Metrics server error: %v", err)
		}
	}()

	// Health server on port 8081
	healthMux := http.NewServeMux()
	healthMux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})
	healthMux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("ok"))
	})

	klog.Info("Starting health server on :8081")
	if err := http.ListenAndServe(":8081", healthMux); err != nil {
		klog.Errorf("Health server error: %v", err)
	}
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
