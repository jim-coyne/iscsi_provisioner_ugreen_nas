#!/bin/bash
#
# Migrate a VM disk from local storage to iSCSI storage
#
# Usage: ./migrate-vm-storage.sh <vm-name> <namespace>
#
# This script:
# 1. Stops the VM
# 2. Clones the disk to iSCSI storage
# 3. Updates the VM to use the new disk
# 4. Starts the VM
#
# After verification, manually delete the old DataVolume
#

set -e

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
BLUE='\033[0;34m'
NC='\033[0m' # No Color

VM_NAME=$1
NAMESPACE=$2
NEW_STORAGE_CLASS="${STORAGE_CLASS:-iscsi-nas}"
TIMEOUT="${TIMEOUT:-600}"

usage() {
    echo "Usage: $0 <vm-name> <namespace>"
    echo ""
    echo "Environment variables:"
    echo "  STORAGE_CLASS  Target StorageClass (default: iscsi-nas)"
    echo "  TIMEOUT        Clone timeout in seconds (default: 600)"
    echo ""
    echo "Examples:"
    echo "  $0 my-vm my-namespace"
    echo "  STORAGE_CLASS=iscsi-nas TIMEOUT=900 $0 my-vm my-namespace"
    exit 1
}

if [ -z "$VM_NAME" ] || [ -z "$NAMESPACE" ]; then
    usage
fi

echo ""
echo -e "${BLUE}=============================================="
echo "VM Storage Migration"
echo "==============================================${NC}"
echo ""
echo "VM Name:         $VM_NAME"
echo "Namespace:       $NAMESPACE"
echo "Target Storage:  $NEW_STORAGE_CLASS"
echo ""

# Check if logged in
if ! oc whoami &>/dev/null; then
    echo -e "${RED}ERROR: Not logged into OpenShift. Please run 'oc login' first.${NC}"
    exit 1
fi

# Check if virtctl is available
if ! command -v virtctl &>/dev/null; then
    echo -e "${YELLOW}WARNING: virtctl not found. Will use oc commands instead.${NC}"
    USE_VIRTCTL=false
else
    USE_VIRTCTL=true
fi

# Check if VM exists
if ! oc get vm "$VM_NAME" -n "$NAMESPACE" &>/dev/null; then
    echo -e "${RED}ERROR: VM '$VM_NAME' not found in namespace '$NAMESPACE'${NC}"
    exit 1
fi

# Check if target StorageClass exists
if ! oc get storageclass "$NEW_STORAGE_CLASS" &>/dev/null; then
    echo -e "${RED}ERROR: StorageClass '$NEW_STORAGE_CLASS' not found${NC}"
    exit 1
fi

# Get current VM status
VM_RUNNING=$(oc get vm "$VM_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.running}')
echo "VM currently running: $VM_RUNNING"

# Get the current DataVolume name (first disk)
DV_NAME=$(oc get vm "$VM_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.template.spec.volumes[0].dataVolume.name}' 2>/dev/null || echo "")

if [ -z "$DV_NAME" ]; then
    # Try getting PVC directly
    DV_NAME=$(oc get vm "$VM_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.template.spec.volumes[0].persistentVolumeClaim.claimName}' 2>/dev/null || echo "")
fi

if [ -z "$DV_NAME" ]; then
    echo -e "${RED}ERROR: Could not determine disk name for VM '$VM_NAME'${NC}"
    echo "Please check the VM configuration manually."
    exit 1
fi

echo "Current disk: $DV_NAME"

# Check if PVC exists
if ! oc get pvc "$DV_NAME" -n "$NAMESPACE" &>/dev/null; then
    echo -e "${RED}ERROR: PVC '$DV_NAME' not found in namespace '$NAMESPACE'${NC}"
    exit 1
fi

# Get current StorageClass
CURRENT_SC=$(oc get pvc "$DV_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.storageClassName}')
echo "Current StorageClass: $CURRENT_SC"

if [ "$CURRENT_SC" == "$NEW_STORAGE_CLASS" ]; then
    echo -e "${YELLOW}WARNING: Disk is already on '$NEW_STORAGE_CLASS' storage${NC}"
    read -p "Continue anyway? (y/N): " confirm
    if [ "$confirm" != "y" ] && [ "$confirm" != "Y" ]; then
        exit 0
    fi
fi

# Get the PVC size
PVC_SIZE=$(oc get pvc "$DV_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.resources.requests.storage}')
echo "Disk size: $PVC_SIZE"

# Generate new DataVolume name
NEW_DV_NAME="${VM_NAME}-disk-iscsi"
echo "New disk name: $NEW_DV_NAME"
echo ""

# Check if new DV already exists
if oc get dv "$NEW_DV_NAME" -n "$NAMESPACE" &>/dev/null; then
    echo -e "${YELLOW}WARNING: DataVolume '$NEW_DV_NAME' already exists${NC}"
    read -p "Delete and recreate? (y/N): " confirm
    if [ "$confirm" == "y" ] || [ "$confirm" == "Y" ]; then
        oc delete dv "$NEW_DV_NAME" -n "$NAMESPACE" --wait=true
    else
        exit 1
    fi
fi

# Confirm migration
echo -e "${YELLOW}This will:"
echo "  1. Stop the VM (if running)"
echo "  2. Clone disk '$DV_NAME' to '$NEW_DV_NAME' on '$NEW_STORAGE_CLASS'"
echo "  3. Update VM to use the new disk"
echo -e "  4. Start the VM${NC}"
echo ""
read -p "Proceed with migration? (y/N): " confirm
if [ "$confirm" != "y" ] && [ "$confirm" != "Y" ]; then
    echo "Migration cancelled."
    exit 0
fi

echo ""
echo -e "${BLUE}Step 1: Stopping VM...${NC}"
if [ "$VM_RUNNING" == "true" ]; then
    if [ "$USE_VIRTCTL" == "true" ]; then
        virtctl stop "$VM_NAME" -n "$NAMESPACE"
    else
        oc patch vm "$VM_NAME" -n "$NAMESPACE" --type merge -p '{"spec":{"running":false}}'
    fi
    
    # Wait for VM to stop
    echo "Waiting for VM to stop..."
    for i in {1..60}; do
        if ! oc get vmi "$VM_NAME" -n "$NAMESPACE" &>/dev/null; then
            echo -e "${GREEN}✓${NC} VM stopped"
            break
        fi
        sleep 2
    done
else
    echo -e "${GREEN}✓${NC} VM already stopped"
fi

echo ""
echo -e "${BLUE}Step 2: Cloning disk to iSCSI storage...${NC}"
cat <<EOF | oc apply -f -
apiVersion: cdi.kubevirt.io/v1beta1
kind: DataVolume
metadata:
  name: $NEW_DV_NAME
  namespace: $NAMESPACE
spec:
  storage:
    storageClassName: $NEW_STORAGE_CLASS
    accessModes:
      - ReadWriteOnce
    volumeMode: Block
    resources:
      requests:
        storage: $PVC_SIZE
  source:
    pvc:
      namespace: $NAMESPACE
      name: $DV_NAME
EOF

# Wait for clone to complete
echo "Waiting for clone to complete (timeout: ${TIMEOUT}s)..."
if oc wait --for=jsonpath='{.status.phase}'=Succeeded "dv/$NEW_DV_NAME" -n "$NAMESPACE" --timeout="${TIMEOUT}s"; then
    echo -e "${GREEN}✓${NC} Clone completed successfully"
else
    echo -e "${RED}ERROR: Clone did not complete within ${TIMEOUT} seconds${NC}"
    echo "Check status: oc get dv $NEW_DV_NAME -n $NAMESPACE"
    exit 1
fi

echo ""
echo -e "${BLUE}Step 3: Updating VM to use new disk...${NC}"

# Check if VM uses dataVolume or persistentVolumeClaim reference
if oc get vm "$VM_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.template.spec.volumes[0].dataVolume}' &>/dev/null; then
    # Using dataVolume reference
    oc patch vm "$VM_NAME" -n "$NAMESPACE" --type=json -p="[
      {\"op\": \"replace\", \"path\": \"/spec/template/spec/volumes/0/dataVolume/name\", \"value\": \"$NEW_DV_NAME\"}
    ]"
else
    # Using persistentVolumeClaim reference
    oc patch vm "$VM_NAME" -n "$NAMESPACE" --type=json -p="[
      {\"op\": \"replace\", \"path\": \"/spec/template/spec/volumes/0/persistentVolumeClaim/claimName\", \"value\": \"$NEW_DV_NAME\"}
    ]"
fi
echo -e "${GREEN}✓${NC} VM updated"

echo ""
echo -e "${BLUE}Step 4: Starting VM...${NC}"
if [ "$USE_VIRTCTL" == "true" ]; then
    virtctl start "$VM_NAME" -n "$NAMESPACE"
else
    oc patch vm "$VM_NAME" -n "$NAMESPACE" --type merge -p '{"spec":{"running":true}}'
fi

# Wait for VM to start
echo "Waiting for VM to start..."
for i in {1..60}; do
    PHASE=$(oc get vmi "$VM_NAME" -n "$NAMESPACE" -o jsonpath='{.status.phase}' 2>/dev/null || echo "")
    if [ "$PHASE" == "Running" ]; then
        echo -e "${GREEN}✓${NC} VM is running"
        break
    fi
    sleep 2
done

echo ""
echo -e "${BLUE}=============================================="
echo "Migration Summary"
echo "==============================================${NC}"
echo ""
echo "VM:              $VM_NAME"
echo "Old disk:        $DV_NAME (StorageClass: $CURRENT_SC)"
echo "New disk:        $NEW_DV_NAME (StorageClass: $NEW_STORAGE_CLASS)"
echo ""

# Verify
echo "Current PVC status:"
oc get pvc -n "$NAMESPACE" -o custom-columns='NAME:.metadata.name,STORAGECLASS:.spec.storageClassName,SIZE:.spec.resources.requests.storage,STATUS:.status.phase' | grep -E "^NAME|$NEW_DV_NAME|$DV_NAME"

echo ""
echo -e "${GREEN}=============================================="
echo "Migration complete!"
echo "==============================================${NC}"
echo ""
echo -e "${YELLOW}IMPORTANT: Verify the VM is working correctly before deleting the old disk.${NC}"
echo ""
echo "To verify VM:"
echo "  oc get vmi $VM_NAME -n $NAMESPACE"
echo "  virtctl console $VM_NAME -n $NAMESPACE"
echo ""
echo "To delete the old disk (after verification):"
echo "  oc delete dv $DV_NAME -n $NAMESPACE"
echo "  # or"
echo "  oc delete pvc $DV_NAME -n $NAMESPACE"
echo ""
