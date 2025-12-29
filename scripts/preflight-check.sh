#!/bin/bash
# Pre-flight validation for OpenShift deployment

set -e

echo "======================================"
echo "iSCSI NAS Provisioner - Pre-flight Check"
echo "======================================"
echo ""

ERRORS=0
WARNINGS=0

# Colors
RED='\033[0;31m'
YELLOW='\033[1;33m'
GREEN='\033[0;32m'
NC='\033[0m' # No Color

error() {
    echo -e "${RED}✗ ERROR: $1${NC}"
    ((ERRORS++))
}

warning() {
    echo -e "${YELLOW}⚠ WARNING: $1${NC}"
    ((WARNINGS++))
}

success() {
    echo -e "${GREEN}✓ $1${NC}"
}

info() {
    echo "ℹ $1"
}

echo "1. Checking OpenShift CLI..."
if command -v oc &> /dev/null; then
    success "oc command found"
    OC_VERSION=$(oc version --client -o json 2>/dev/null | grep -o '"gitVersion":"[^"]*"' | cut -d'"' -f4 || echo "unknown")
    info "  Version: $OC_VERSION"
else
    error "oc command not found. Please install OpenShift CLI"
fi

echo ""
echo "2. Checking OpenShift connection..."
if oc whoami &> /dev/null; then
    USER=$(oc whoami)
    SERVER=$(oc whoami --show-server)
    success "Connected to OpenShift"
    info "  User: $USER"
    info "  Server: $SERVER"
else
    error "Not logged into OpenShift. Run 'oc login' first"
fi

echo ""
echo "3. Checking cluster admin permissions..."
if oc auth can-i create clusterrole &> /dev/null; then
    success "User has cluster-admin permissions"
else
    warning "User may not have cluster-admin permissions (required for StorageClass and ClusterRole)"
fi

echo ""
echo "4. Checking NAS connectivity..."
NAS_HOST="${NAS_HOST:-192.168.1.100}"
NAS_USER="${NAS_USER:-nas-operator}"

if ping -c 1 -W 2 $NAS_HOST &> /dev/null; then
    success "NAS $NAS_HOST is reachable"
else
    error "Cannot ping NAS at $NAS_HOST"
fi

if ssh -o BatchMode=yes -o ConnectTimeout=5 $NAS_USER@$NAS_HOST "echo OK" &> /dev/null 2>&1; then
    success "SSH authentication to NAS working (key-based)"
elif ssh -o ConnectTimeout=5 $NAS_USER@$NAS_HOST "echo OK" 2>&1 | grep -q "password"; then
    warning "SSH requires password (key-based auth recommended)"
else
    error "Cannot SSH to NAS at $NAS_USER@$NAS_HOST"
fi

echo ""
echo "5. Checking NAS iSCSI configuration..."
if nc -z -w5 $NAS_HOST 3260 2>/dev/null; then
    success "iSCSI port 3260 is open on NAS"
else
    warning "Cannot connect to iSCSI port 3260 on NAS"
fi

echo ""
echo "6. Checking worker nodes..."
NODES=$(oc get nodes -l node-role.kubernetes.io/worker --no-headers 2>/dev/null | wc -l)
if [ "$NODES" -gt 0 ]; then
    success "Found $NODES worker node(s)"
    
    # Check if nodes have iscsi-initiator-utils
    info "  Checking iSCSI initiator on nodes..."
    NODE=$(oc get nodes -l node-role.kubernetes.io/worker -o jsonpath='{.items[0].metadata.name}')
    if oc debug node/$NODE -- chroot /host rpm -q iscsi-initiator-utils &> /dev/null; then
        success "  iscsi-initiator-utils installed on nodes"
    else
        warning "  iscsi-initiator-utils may not be installed on nodes"
    fi
    
    # Check iscsid service
    if oc debug node/$NODE -- chroot /host systemctl is-active iscsid &> /dev/null; then
        success "  iscsid service is running"
    else
        warning "  iscsid service may not be running on nodes"
    fi
else
    error "No worker nodes found"
fi

echo ""
echo "7. Checking namespace..."
if oc get namespace iscsi-provisioner &> /dev/null; then
    warning "Namespace 'iscsi-provisioner' already exists"
else
    success "Namespace 'iscsi-provisioner' available"
fi

echo ""
echo "8. Checking image build tools..."
if command -v podman &> /dev/null; then
    success "podman found"
elif command -v docker &> /dev/null; then
    success "docker found"
else
    warning "Neither podman nor docker found (needed to build image)"
fi

echo ""
echo "9. Checking required files..."
REQUIRED_FILES=(
    "deploy/manifests.yaml"
    "Dockerfile"
    "main.go"
    "controllers/provisioner_controller.go"
    "pkg/nas/client.go"
)

for file in "${REQUIRED_FILES[@]}"; do
    if [ -f "$file" ]; then
        success "  $file exists"
    else
        error "  $file not found"
    fi
done

echo ""
echo "10. Checking Secret configuration..."
if grep -q "CHANGE_ME" deploy/manifests.yaml; then
    warning "NAS_HOST and/or NAS_USER still set to 'CHANGE_ME' in manifests.yaml"
    warning "  Update these values before deploying"
fi

if grep -q "PASTE_YOUR_PRIVATE_KEY_HERE" deploy/manifests.yaml; then
    warning "SSH private key placeholder found in manifests.yaml"
    warning "  Replace with your actual SSH private key or use ./scripts/generate-ssh-secret.sh"
fi

if [ -f "deploy/nas-credentials-with-key.yaml" ]; then
    success "  SSH key-based secret file found"
else
    info "  No SSH key secret found (run ./scripts/generate-ssh-secret.sh)"
fi

echo ""
echo "11. Checking StorageClass configuration..."
if grep -q '"true"' deploy/manifests.yaml | grep -q "is-default-class"; then
    warning "StorageClass is set as default - ensure this is intentional"
else
    info "  StorageClass is not default"
fi

echo ""
echo "======================================"
echo "Summary:"
echo "======================================"
if [ $ERRORS -eq 0 ] && [ $WARNINGS -eq 0 ]; then
    echo -e "${GREEN}✓ All checks passed! Ready to deploy.${NC}"
    echo ""
    echo "Next steps:"
    echo "  1. Build image: make docker-build"
    echo "  2. Push image to registry"
    echo "  3. Update image reference in deploy/manifests.yaml"
    echo "  4. Deploy: oc apply -f deploy/manifests.yaml"
    exit 0
elif [ $ERRORS -eq 0 ]; then
    echo -e "${YELLOW}⚠ $WARNINGS warning(s) found${NC}"
    echo ""
    echo "You can proceed with deployment, but review the warnings above."
    exit 0
else
    echo -e "${RED}✗ $ERRORS error(s) and $WARNINGS warning(s) found${NC}"
    echo ""
    echo "Please fix the errors above before deploying."
    exit 1
fi
