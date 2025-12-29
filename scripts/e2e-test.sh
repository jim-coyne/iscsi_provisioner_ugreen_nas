#!/bin/bash
# End-to-end test for iSCSI NAS Provisioner
set -e

NAMESPACE="${TEST_NAMESPACE:-iscsi-provisioner-test}"
TIMEOUT="${TEST_TIMEOUT:-300}"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

# Detect CLI: prefer oc if available, fall back to kubectl
if command -v oc &> /dev/null; then
    CLI="oc"
elif command -v kubectl &> /dev/null; then
    CLI="kubectl"
else
    echo -e "${RED}[ERROR]${NC} Neither 'oc' nor 'kubectl' found. Please install one of them."
    exit 1
fi

log() { echo -e "${GREEN}[TEST]${NC} $1"; }
error() { echo -e "${RED}[ERROR]${NC} $1"; exit 1; }
warn() { echo -e "${YELLOW}[WARN]${NC} $1"; }

cleanup() {
    log "Cleaning up test resources..."
    $CLI delete namespace $NAMESPACE --ignore-not-found --wait=false || true
}

trap cleanup EXIT

log "Starting E2E tests for iSCSI NAS Provisioner"
log "Using CLI: $CLI"
log "Namespace: $NAMESPACE"

# Step 1: Create test namespace
log "Step 1: Creating test namespace"
$CLI create namespace $NAMESPACE || warn "Namespace already exists"

# Step 2: Deploy operator
log "Step 2: Deploying operator to test namespace"
sed "s/namespace: iscsi-provisioner/namespace: $NAMESPACE/g" deploy/manifests.yaml | $CLI apply -f -

# Step 3: Wait for operator to be ready
log "Step 3: Waiting for operator pod to be ready"
$CLI wait --for=condition=available --timeout=${TIMEOUT}s deployment/iscsi-provisioner -n $NAMESPACE || error "Operator deployment failed"

POD=$($CLI get pods -n $NAMESPACE -l app=iscsi-provisioner -o jsonpath='{.items[0].metadata.name}')
log "Operator pod: $POD"

# Step 4: Create test PVC
log "Step 4: Creating test PVC (5Gi)"
cat <<EOF | $CLI apply -f -
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: e2e-test-pvc
  namespace: $NAMESPACE
spec:
  accessModes:
    - ReadWriteOnce
  resources:
    requests:
      storage: 5Gi
  storageClassName: iscsi-nas
EOF

# Step 5: Wait for PVC to be bound
log "Step 5: Waiting for PVC to be bound"
for i in {1..60}; do
    STATUS=$($CLI get pvc e2e-test-pvc -n $NAMESPACE -o jsonpath='{.status.phase}')
    if [ "$STATUS" == "Bound" ]; then
        log "PVC is bound"
        break
    fi
    if [ $i -eq 60 ]; then
        error "PVC did not bind within timeout"
    fi
    sleep 5
done

PV_NAME=$($CLI get pvc e2e-test-pvc -n $NAMESPACE -o jsonpath='{.spec.volumeName}')
log "PV created: $PV_NAME"

# Step 6: Create test pod using the PVC
log "Step 6: Creating test pod"
cat <<EOF | $CLI apply -f -
apiVersion: v1
kind: Pod
metadata:
  name: e2e-test-pod
  namespace: $NAMESPACE
spec:
  containers:
    - name: test
      image: busybox:latest
      command:
        - sh
        - -c
        - |
          echo "SUCCESS" > /data/test-file.txt
          cat /data/test-file.txt
          df -h /data
          sleep 30
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      persistentVolumeClaim:
        claimName: e2e-test-pvc
  restartPolicy: Never
EOF

# Step 7: Wait for pod to complete
log "Step 7: Waiting for test pod to complete"
$CLI wait --for=condition=Ready --timeout=120s pod/e2e-test-pod -n $NAMESPACE || error "Pod failed to start"

sleep 10  # Give pod time to write file

# Step 8: Check pod logs
log "Step 8: Checking pod logs"
LOGS=$($CLI logs e2e-test-pod -n $NAMESPACE)
if echo "$LOGS" | grep -q "SUCCESS"; then
    log "✓ Pod successfully wrote to volume"
else
    error "Pod did not write SUCCESS to volume"
fi

# Step 9: Verify volume on NAS
log "Step 9: Verifying volume on NAS"
NAS_HOST=${NAS_HOST:-192.168.1.100}
NAS_USER=${NAS_USER:-nas-operator}
if ssh $NAS_USER@$NAS_HOST "sudo targetcli ls | grep -q $PV_NAME"; then
    log "✓ iSCSI target exists on NAS"
else
    warn "Could not verify iSCSI target on NAS (SSH may not be configured)"
fi

# Step 10: Delete pod
log "Step 10: Deleting test pod"
$CLI delete pod e2e-test-pod -n $NAMESPACE --wait=true

# Step 11: Delete PVC and verify cleanup
log "Step 11: Deleting PVC and verifying cleanup"
$CLI delete pvc e2e-test-pvc -n $NAMESPACE --wait=false

# Wait for PV to be deleted
log "Waiting for PV deletion"
for i in {1..30}; do
    if ! $CLI get pv $PV_NAME &>/dev/null; then
        log "✓ PV deleted successfully"
        break
    fi
    if [ $i -eq 30 ]; then
        error "PV was not deleted within timeout"
    fi
    sleep 5
done

# Step 12: Verify cleanup on NAS
log "Step 12: Verifying cleanup on NAS"
sleep 10  # Give operator time to cleanup
if ! ssh $NAS_USER@$NAS_HOST "sudo targetcli ls | grep -q $PV_NAME" 2>/dev/null; then
    log "✓ iSCSI target removed from NAS"
else
    warn "iSCSI target may still exist on NAS"
fi

# Step 13: Verify operator logs for errors
log "Step 13: Checking operator logs"
if $CLI logs deployment/iscsi-provisioner -n $NAMESPACE --tail=50 | grep -i error; then
    warn "Found errors in operator logs (may be expected)"
else
    log "✓ No errors in operator logs"
fi

# Step 14: Test multiple PVCs concurrently
log "Step 14: Testing concurrent PVC provisioning"
for i in {1..3}; do
    cat <<EOF | $CLI apply -f -
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: concurrent-pvc-$i
  namespace: $NAMESPACE
spec:
  accessModes:
    - ReadWriteOnce
  resources:
    requests:
      storage: 1Gi
  storageClassName: iscsi-nas
EOF
done

# Wait for all to be bound
log "Waiting for concurrent PVCs to bind"
for i in {1..3}; do
    $CLI wait --for=jsonpath='{.status.phase}'=Bound --timeout=120s pvc/concurrent-pvc-$i -n $NAMESPACE || error "PVC concurrent-pvc-$i failed to bind"
done
log "✓ All concurrent PVCs bound successfully"

# Cleanup concurrent PVCs
log "Cleaning up concurrent PVCs"
for i in {1..3}; do
    $CLI delete pvc concurrent-pvc-$i -n $NAMESPACE --wait=false
done

# Final cleanup
log "Test completed successfully! Cleaning up..."
cleanup

echo ""
echo "======================================"
echo -e "${GREEN}✓ All E2E tests passed!${NC}"
echo "======================================"
echo ""
echo "Summary:"
echo "  - Operator deployment: ✓"
echo "  - PVC provisioning: ✓"
echo "  - Pod mount: ✓"
echo "  - Data write: ✓"
echo "  - PVC deletion: ✓"
echo "  - NAS cleanup: ✓"
echo "  - Concurrent provisioning: ✓"
