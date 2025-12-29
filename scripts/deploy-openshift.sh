#!/bin/bash
# OpenShift deployment script for iSCSI NAS Provisioner

set -e

# Configuration
NAMESPACE="iscsi-provisioner"
IMAGE_NAME="iscsi-nas-provisioner"
IMAGE_TAG="${IMAGE_TAG:-v1.0.0}"
USE_INTERNAL_REGISTRY="${USE_INTERNAL_REGISTRY:-true}"

# Colors
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
NC='\033[0m'

info() {
    echo -e "${GREEN}[INFO]${NC} $1"
}

error() {
    echo -e "${RED}[ERROR]${NC} $1"
    exit 1
}

warning() {
    echo -e "${YELLOW}[WARNING]${NC} $1"
}

echo "======================================"
echo "iSCSI NAS Provisioner - OpenShift Deployment"
echo "======================================"
echo ""

# Check prerequisites
info "Checking prerequisites..."

if ! command -v oc &> /dev/null; then
    error "oc command not found. Please install OpenShift CLI"
fi

if ! oc whoami &> /dev/null; then
    error "Not logged into OpenShift. Run 'oc login' first"
fi

if ! command -v podman &> /dev/null && ! command -v docker &> /dev/null; then
    error "Neither podman nor docker found. Please install one"
fi

BUILD_CMD="podman"
if ! command -v podman &> /dev/null; then
    BUILD_CMD="docker"
fi

info "Using $BUILD_CMD for image operations"
echo ""

# Determine registry
if [ "$USE_INTERNAL_REGISTRY" = "true" ]; then
    # Get OpenShift internal registry
    REGISTRY=$(oc get route default-route -n openshift-image-registry --template='{{ .spec.host }}' 2>/dev/null || echo "")
    
    if [ -z "$REGISTRY" ]; then
        warning "Internal registry route not found, trying service"
        REGISTRY="image-registry.openshift-image-registry.svc:5000"
    fi
    
    FULL_IMAGE="$REGISTRY/$NAMESPACE/$IMAGE_NAME:$IMAGE_TAG"
    info "Using OpenShift internal registry: $REGISTRY"
else
    # Use external registry
    if [ -z "$EXTERNAL_REGISTRY" ]; then
        error "EXTERNAL_REGISTRY not set. Example: export EXTERNAL_REGISTRY=quay.io/username"
    fi
    FULL_IMAGE="$EXTERNAL_REGISTRY/$IMAGE_NAME:$IMAGE_TAG"
    info "Using external registry: $EXTERNAL_REGISTRY"
fi

echo ""
info "Full image name: $FULL_IMAGE"
echo ""

# Build image
info "Building image..."
$BUILD_CMD build -t $IMAGE_NAME:$IMAGE_TAG -f Dockerfile .

if [ $? -ne 0 ]; then
    error "Image build failed"
fi

info "Image built successfully"
echo ""

# Tag image
info "Tagging image for registry..."
$BUILD_CMD tag $IMAGE_NAME:$IMAGE_TAG $FULL_IMAGE

# Login to registry
info "Logging into registry..."
if [ "$USE_INTERNAL_REGISTRY" = "true" ]; then
    TOKEN=$(oc whoami -t)
    echo $TOKEN | $BUILD_CMD login -u $(oc whoami) --password-stdin $REGISTRY
else
    warning "Please ensure you're logged into $EXTERNAL_REGISTRY"
fi

# Push image
info "Pushing image to registry..."
$BUILD_CMD push $FULL_IMAGE

if [ $? -ne 0 ]; then
    error "Image push failed"
fi

info "Image pushed successfully"
echo ""

# Create namespace
info "Creating namespace..."
if oc get namespace $NAMESPACE &> /dev/null; then
    warning "Namespace $NAMESPACE already exists"
else
    oc create namespace $NAMESPACE
    info "Namespace created"
fi

# Deploy secrets
if [ -f "deploy/nas-credentials-with-key.yaml" ]; then
    info "Deploying SSH key-based credentials..."
    oc apply -f deploy/nas-credentials-with-key.yaml
else
    warning "No SSH key secret found, using password from manifests.yaml"
    if grep -q "CHANGE_ME" deploy/manifests.yaml; then
        error "NAS_PASSWORD still set to 'CHANGE_ME'. Please update it or generate SSH key secret"
    fi
fi

# Update image reference in manifests
info "Updating image reference in manifests..."
TEMP_MANIFEST=$(mktemp)
sed "s|image: iscsi-nas-provisioner:latest|image: $FULL_IMAGE|g" deploy/manifests.yaml > $TEMP_MANIFEST

# Deploy manifests
info "Deploying operator..."
oc apply -f $TEMP_MANIFEST

rm $TEMP_MANIFEST

# Wait for deployment
info "Waiting for deployment to be ready..."
oc wait --for=condition=available --timeout=300s deployment/iscsi-provisioner -n $NAMESPACE

if [ $? -ne 0 ]; then
    error "Deployment failed to become ready"
fi

info "Deployment is ready"
echo ""

# Check status
info "Checking operator status..."
POD=$(oc get pods -n $NAMESPACE -l app=iscsi-provisioner -o jsonpath='{.items[0].metadata.name}')
if [ -n "$POD" ]; then
    info "Operator pod: $POD"
    
    # Show logs
    info "Recent logs:"
    echo "----------------------------------------"
    oc logs $POD -n $NAMESPACE --tail=20
    echo "----------------------------------------"
fi

# Check StorageClass
echo ""
info "Checking StorageClass..."
if oc get storageclass iscsi-nas &> /dev/null; then
    info "StorageClass 'iscsi-nas' created successfully"
    
    if oc get storageclass iscsi-nas -o yaml | grep -q 'is-default-class: "true"'; then
        info "  ✓ Set as default StorageClass"
    else
        info "  Not set as default StorageClass"
    fi
else
    warning "StorageClass not found"
fi

echo ""
echo "======================================"
echo "Deployment Complete!"
echo "======================================"
echo ""
echo "Operator deployed to namespace: $NAMESPACE"
echo "Image: $FULL_IMAGE"
echo ""
echo "Next steps:"
echo "  1. Check operator logs:"
echo "     oc logs -f deployment/iscsi-provisioner -n $NAMESPACE"
echo ""
echo "  2. Test with example PVC:"
echo "     oc apply -f examples/test-pvc.yaml"
echo ""
echo "  3. Watch PVC get bound:"
echo "     oc get pvc test-pvc -w"
echo ""
echo "  4. OpenShift Console:"
echo "     Operators → Installed Operators → $NAMESPACE"
echo ""
