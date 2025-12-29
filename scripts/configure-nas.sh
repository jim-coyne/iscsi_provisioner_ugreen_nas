#!/bin/bash
# NAS Configuration Helper Script
# Run this script ON THE NAS to prepare it for iSCSI provisioning

set -e

echo "=== iSCSI NAS Configuration Script ==="
echo "This script will prepare your NAS for dynamic iSCSI provisioning"
echo ""

# Check if running as root
if [ "$EUID" -ne 0 ]; then 
  echo "Please run this script as root or with sudo"
  exit 1
fi

# Detect OS
if [ -f /etc/os-release ]; then
    . /etc/os-release
    OS=$ID
else
    echo "Cannot detect OS"
    exit 1
fi

echo "Detected OS: $OS"
echo ""

# Install targetcli
echo "Installing iSCSI target software..."
case $OS in
    rhel|centos|fedora)
        yum install -y targetcli python3-rtslib || dnf install -y targetcli python3-rtslib
        systemctl enable target
        systemctl start target
        ;;
    ubuntu|debian)
        apt-get update
        apt-get install -y targetcli-fb
        systemctl enable rtslib-fb-targetctl
        systemctl start rtslib-fb-targetctl
        ;;
    *)
        echo "Unsupported OS: $OS"
        echo "Please install targetcli manually"
        exit 1
        ;;
esac

# Create directory for LUNs (UGREEN NAS uses /volume1/@iscsi/LUN/thick/)
echo "Creating directory for LUNs..."
mkdir -p /volume1/@iscsi/LUN/thick
chmod 755 /volume1/@iscsi/LUN/thick

# Configure firewall
echo "Configuring firewall..."
if command -v firewall-cmd &> /dev/null; then
    firewall-cmd --permanent --add-port=3260/tcp
    firewall-cmd --reload
    echo "Firewall configured for iSCSI (port 3260)"
elif command -v ufw &> /dev/null; then
    ufw allow 3260/tcp
    echo "Firewall configured for iSCSI (port 3260)"
else
    echo "No firewall detected, skipping firewall configuration"
fi

# Configure sudo for passwordless targetcli (for operator)
OPERATOR_USER=${OPERATOR_USER:-nas-operator}
echo "Configuring sudo access for user: $OPERATOR_USER"

if ! id "$OPERATOR_USER" &>/dev/null; then
    echo "Warning: User $OPERATOR_USER does not exist"
    echo "Please create the user or set OPERATOR_USER environment variable"
else
    cat > /etc/sudoers.d/iscsi-provisioner <<EOF
# Allow iSCSI provisioner user to manage targetcli
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/targetcli
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/targetcli *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/tgtadm
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/tgtadm *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/mkdir
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/mkdir *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/fallocate
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/fallocate *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/dd
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/dd *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/rm
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/rm *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/chmod
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/chmod *
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/ls
$OPERATOR_USER ALL=(ALL) NOPASSWD: /usr/bin/ls *
EOF
    chmod 440 /etc/sudoers.d/iscsi-provisioner
    echo "Sudo access configured"
fi

# Test targetcli
echo ""
echo "Testing targetcli..."
if targetcli ls &>/dev/null; then
    echo "✓ targetcli is working"
else
    echo "✗ targetcli test failed"
    exit 1
fi

echo ""
echo "=== Configuration Complete ==="
echo ""
echo "NAS is ready for iSCSI dynamic provisioning!"
echo ""
echo "Next steps:"
echo "1. Ensure SSH is enabled and $OPERATOR_USER can login"
echo "2. Test SSH: ssh $OPERATOR_USER@<NAS_IP_ADDRESS>"
echo "3. Update the password in deploy/manifests.yaml"
echo "4. Deploy the operator to OpenShift"
echo ""
echo "Disk usage for /iscsi:"
df -h /iscsi 2>/dev/null || df -h /
