#!/bin/bash
# Performance testing for iSCSI NAS Provisioner

set -e

NAMESPACE="${TEST_NAMESPACE:-iscsi-provisioner-perf}"
NUM_PVCS="${NUM_PVCS:-10}"
PVC_SIZE="${PVC_SIZE:-5Gi}"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

log() { echo -e "${GREEN}[PERF]${NC} $1"; }
error() { echo -e "${RED}[ERROR]${NC} $1"; exit 1; }

log "Performance Test Configuration"
log "  Namespace: $NAMESPACE"
log "  Number of PVCs: $NUM_PVCS"
log "  PVC Size: $PVC_SIZE"
echo ""

# Create namespace
oc create namespace $NAMESPACE || true

# Test 1: Sequential provisioning time
log "Test 1: Sequential Provisioning Performance"
START_TIME=$(date +%s)

for i in $(seq 1 $NUM_PVCS); do
    log "Creating PVC $i/$NUM_PVCS"
    cat <<EOF | oc apply -f -
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: perf-pvc-$i
  namespace: $NAMESPACE
spec:
  accessModes:
    - ReadWriteOnce
  resources:
    requests:
      storage: $PVC_SIZE
  storageClassName: iscsi-nas
EOF
    
    # Wait for this PVC to be bound
    oc wait --for=jsonpath='{.status.phase}'=Bound --timeout=120s pvc/perf-pvc-$i -n $NAMESPACE || error "PVC $i failed to bind"
    
    CURRENT_TIME=$(date +%s)
    ELAPSED=$((CURRENT_TIME - START_TIME))
    RATE=$(echo "scale=2; $i / $ELAPSED" | bc)
    log "  PVC $i bound in ${ELAPSED}s (${RATE} PVCs/sec average)"
done

END_TIME=$(date +%s)
TOTAL_TIME=$((END_TIME - START_TIME))
AVG_TIME=$(echo "scale=2; $TOTAL_TIME / $NUM_PVCS" | bc)

echo ""
log "Sequential Provisioning Results:"
log "  Total time: ${TOTAL_TIME}s"
log "  Average time per PVC: ${AVG_TIME}s"
log "  Throughput: $(echo "scale=2; $NUM_PVCS / $TOTAL_TIME" | bc) PVCs/sec"

# Test 2: Deletion performance
log ""
log "Test 2: Deletion Performance"
START_TIME=$(date +%s)

for i in $(seq 1 $NUM_PVCS); do
    oc delete pvc perf-pvc-$i -n $NAMESPACE --wait=false
done

# Wait for all PVs to be deleted
log "Waiting for all PVs to be deleted..."
sleep 5
while oc get pv -o jsonpath='{.items[?(@.spec.claimRef.namespace=="'$NAMESPACE'")].metadata.name}' | grep -q perf-pvc; do
    COUNT=$(oc get pv -o jsonpath='{.items[?(@.spec.claimRef.namespace=="'$NAMESPACE'")].metadata.name}' | wc -w)
    log "  $COUNT PVs remaining..."
    sleep 5
done

END_TIME=$(date +%s)
DELETE_TIME=$((END_TIME - START_TIME))

log "Deletion Results:"
log "  Total deletion time: ${DELETE_TIME}s"
log "  Average time per deletion: $(echo "scale=2; $DELETE_TIME / $NUM_PVCS" | bc)s"

# Test 3: Operator resource usage
log ""
log "Test 3: Operator Resource Usage"
POD=$(oc get pods -n iscsi-provisioner -l app=iscsi-provisioner -o jsonpath='{.items[0].metadata.name}')
if [ -n "$POD" ]; then
    METRICS=$(oc top pod $POD -n iscsi-provisioner --no-headers 2>/dev/null || echo "N/A")
    log "  Operator pod resources: $METRICS"
else
    log "  Could not find operator pod"
fi

# Cleanup
log ""
log "Cleaning up test namespace"
oc delete namespace $NAMESPACE --wait=false

echo ""
echo "======================================"
echo -e "${GREEN}Performance Test Complete${NC}"
echo "======================================"
