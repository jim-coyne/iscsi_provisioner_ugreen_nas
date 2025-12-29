#!/bin/bash
# Test connectivity and configuration to NAS

NAS_HOST="${NAS_HOST:-192.168.1.100}"
NAS_USER="${NAS_USER:-nas-operator}"

echo "=== iSCSI NAS Provisioner Validation ==="
echo "Testing connectivity to: $NAS_USER@$NAS_HOST"
echo ""

# Test SSH connectivity
echo "1. Testing SSH connectivity..."
if ssh -o ConnectTimeout=5 -o BatchMode=yes $NAS_USER@$NAS_HOST "echo OK" &>/dev/null; then
    echo "   ✓ SSH connection successful"
else
    echo "   ✗ SSH connection failed"
    echo "   Trying with password prompt..."
    if ! ssh -o ConnectTimeout=5 $NAS_USER@$NAS_HOST "echo OK"; then
        echo "   Please ensure:"
        echo "   - NAS is reachable: ping $NAS_HOST"
        echo "   - SSH is enabled on NAS"
        echo "   - User $NAS_USER exists and has correct password"
        exit 1
    fi
fi

# Test sudo permissions
echo ""
echo "2. Testing sudo permissions..."
if ssh $NAS_USER@$NAS_HOST "sudo -n targetcli ls" &>/dev/null; then
    echo "   ✓ Sudo access to targetcli works"
else
    echo "   ✗ Sudo access failed"
    echo "   Run configure-nas.sh on the NAS to configure sudo"
    exit 1
fi

# Test targetcli
echo ""
echo "3. Testing targetcli..."
TARGETCLI_OUTPUT=$(ssh $NAS_USER@$NAS_HOST "sudo targetcli ls" 2>&1)
if [ $? -eq 0 ]; then
    echo "   ✓ targetcli is working"
    echo ""
    echo "   Current iSCSI configuration:"
    echo "$TARGETCLI_OUTPUT" | grep -E "(iqn\.|backstores|luns)" | head -10
else
    echo "   ✗ targetcli failed"
    echo "   Output: $TARGETCLI_OUTPUT"
    exit 1
fi

# Test iSCSI port
echo ""
echo "4. Testing iSCSI port (3260)..."
if nc -z -w5 $NAS_HOST 3260 2>/dev/null; then
    echo "   ✓ iSCSI port 3260 is open"
else
    echo "   ✗ Cannot connect to port 3260"
    echo "   Ensure firewall allows iSCSI traffic"
fi

# Check directory
echo ""
echo "5. Checking /iscsi/luns directory..."
DIR_INFO=$(ssh $NAS_USER@$NAS_HOST "ls -ld /iscsi/luns 2>/dev/null")
if [ $? -eq 0 ]; then
    echo "   ✓ Directory exists: $DIR_INFO"
    DISK_SPACE=$(ssh $NAS_USER@$NAS_HOST "df -h /iscsi 2>/dev/null || df -h /" | tail -1 | awk '{print $4}')
    echo "   Available space: $DISK_SPACE"
else
    echo "   ✗ Directory does not exist"
    echo "   Creating directory..."
    ssh $NAS_USER@$NAS_HOST "sudo mkdir -p /iscsi/luns"
fi

# Test from OpenShift nodes (if oc available)
if command -v oc &> /dev/null && oc whoami &>/dev/null; then
    echo ""
    echo "6. Testing from OpenShift nodes..."
    
    # Get a node
    NODE=$(oc get nodes -o jsonpath='{.items[0].metadata.name}')
    if [ -n "$NODE" ]; then
        echo "   Testing from node: $NODE"
        
        # Check if iscsi-initiator-utils is installed
        if oc debug node/$NODE -- chroot /host rpm -q iscsi-initiator-utils &>/dev/null; then
            echo "   ✓ iscsi-initiator-utils is installed on nodes"
        else
            echo "   ⚠  iscsi-initiator-utils may not be installed on nodes"
            echo "      Install with: yum install iscsi-initiator-utils"
        fi
        
        # Check network connectivity from node
        if oc debug node/$NODE -- chroot /host timeout 5 bash -c "echo > /dev/tcp/$NAS_HOST/3260" &>/dev/null; then
            echo "   ✓ Nodes can reach NAS on port 3260"
        else
            echo "   ✗ Nodes cannot reach NAS on port 3260"
            echo "      Check network policies and firewall rules"
        fi
    fi
fi

echo ""
echo "=== Validation Complete ==="
echo ""
echo "If all checks passed, you're ready to deploy!"
echo "  kubectl apply -f deploy/manifests.yaml"
echo ""
echo "To monitor the operator:"
echo "  kubectl logs -f deployment/iscsi-provisioner -n iscsi-provisioner"
