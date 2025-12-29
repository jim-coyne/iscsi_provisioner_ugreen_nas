#!/bin/bash
#
# Configure OpenShift Virtualization to use iscsi-nas StorageClass
# for all VM storage by default, while keeping LVM as the cluster default.
#
# Prerequisites:
# - OpenShift Virtualization operator installed
# - iscsi-nas StorageClass deployed (oc apply -f deploy/manifests.yaml)
# - Logged into OpenShift as cluster-admin
#

set -e

# Colors for output
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m' # No Color

STORAGE_CLASS="${STORAGE_CLASS:-iscsi-nas}"
CNV_NAMESPACE="${CNV_NAMESPACE:-openshift-cnv}"

echo "=============================================="
echo "OpenShift Virtualization Storage Configuration"
echo "=============================================="
echo ""
echo "StorageClass: ${STORAGE_CLASS}"
echo "CNV Namespace: ${CNV_NAMESPACE}"
echo ""

# Check if logged in
if ! oc whoami &>/dev/null; then
    echo -e "${RED}ERROR: Not logged into OpenShift. Please run 'oc login' first.${NC}"
    exit 1
fi

# Check if OpenShift Virtualization is installed
if ! oc get hyperconverged kubevirt-hyperconverged -n "${CNV_NAMESPACE}" &>/dev/null; then
    echo -e "${RED}ERROR: OpenShift Virtualization not found in namespace ${CNV_NAMESPACE}${NC}"
    echo "Please install OpenShift Virtualization operator first."
    exit 1
fi

# Check if StorageClass exists
if ! oc get storageclass "${STORAGE_CLASS}" &>/dev/null; then
    echo -e "${RED}ERROR: StorageClass '${STORAGE_CLASS}' not found${NC}"
    echo "Please deploy the operator first: oc apply -f deploy/manifests.yaml"
    exit 1
fi

echo -e "${GREEN}✓${NC} Prerequisites verified"
echo ""

# Step 1: Configure CDI scratch space
echo "Step 1: Configuring CDI scratch space storage..."
if oc patch cdi cdi --type merge -p "{
  \"spec\": {
    \"config\": {
      \"scratchSpaceStorageClass\": \"${STORAGE_CLASS}\"
    }
  }
}" 2>/dev/null; then
    echo -e "${GREEN}✓${NC} CDI scratch space configured to use ${STORAGE_CLASS}"
else
    echo -e "${YELLOW}⚠${NC} CDI configuration skipped (may already be set)"
fi

# Step 2: Configure StorageProfile for block mode (optimal for VMs)
echo ""
echo "Step 2: Configuring StorageProfile for block mode..."
if oc patch storageprofile "${STORAGE_CLASS}" --type merge -p '{
  "spec": {
    "claimPropertySets": [{
      "accessModes": ["ReadWriteOnce"],
      "volumeMode": "Block"
    }]
  }
}' 2>/dev/null; then
    echo -e "${GREEN}✓${NC} StorageProfile configured for Block volumeMode"
else
    echo -e "${YELLOW}⚠${NC} StorageProfile configuration skipped (may already be set)"
fi

# Step 3: Annotate StorageProfile as default for virtualization
echo ""
echo "Step 3: Setting ${STORAGE_CLASS} as default for virtualization..."
if oc annotate storageprofile "${STORAGE_CLASS}" \
    storageclass.kubevirt.io/is-default-virt-class=true --overwrite 2>/dev/null; then
    echo -e "${GREEN}✓${NC} StorageProfile annotated as default for VMs"
else
    echo -e "${YELLOW}⚠${NC} Annotation may already exist"
fi

# Step 4: Remove virtualization default from other StorageProfiles (optional)
echo ""
echo "Step 4: Removing virtualization default from other StorageClasses..."
for sc in $(oc get storageclass -o jsonpath='{.items[*].metadata.name}'); do
    if [ "${sc}" != "${STORAGE_CLASS}" ]; then
        if oc get storageprofile "${sc}" -o jsonpath='{.metadata.annotations}' 2>/dev/null | grep -q "is-default-virt-class"; then
            oc annotate storageprofile "${sc}" storageclass.kubevirt.io/is-default-virt-class- --overwrite 2>/dev/null || true
            echo -e "${GREEN}✓${NC} Removed virtualization default from ${sc}"
        fi
    fi
done

# Verify configuration
echo ""
echo "=============================================="
echo "Verification"
echo "=============================================="
echo ""

echo "CDI Configuration:"
oc get cdi cdi -o jsonpath='{.spec.config.scratchSpaceStorageClass}' 2>/dev/null && echo "" || echo "(not set)"

echo ""
echo "StorageProfile for ${STORAGE_CLASS}:"
oc get storageprofile "${STORAGE_CLASS}" -o yaml 2>/dev/null | grep -A5 "claimPropertySets:" || echo "(default settings)"

echo ""
echo "Default virtualization StorageClass:"
oc get storageprofile -o custom-columns='NAME:.metadata.name,VIRT-DEFAULT:.metadata.annotations.storageclass\.kubevirt\.io/is-default-virt-class' 2>/dev/null | grep -v "<none>" || echo "None explicitly set"

echo ""
echo "=============================================="
echo -e "${GREEN}Configuration complete!${NC}"
echo "=============================================="
echo ""
echo "VMs created in OpenShift Virtualization will now use '${STORAGE_CLASS}' by default."
echo "Your cluster default StorageClass remains unchanged."
echo ""
echo "To verify, create a test VM and check its DataVolume:"
echo "  oc get dv -A -o custom-columns='NAME:.metadata.name,STORAGE:.spec.storage.storageClassName'"
echo ""
