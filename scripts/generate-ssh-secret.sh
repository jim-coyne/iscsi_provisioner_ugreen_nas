#!/bin/bash
# Generate SSH key-based Secret for iSCSI NAS Provisioner

set -e

NAS_HOST="${NAS_HOST:-192.168.1.100}"
NAS_USER="${NAS_USER:-nas-operator}"
NAS_IQN="${NAS_IQN:-iqn.2025-12.local.nas}"
SSH_KEY_PATH="${SSH_KEY_PATH:-$HOME/.ssh/id_rsa}"

echo "=== SSH Key-Based Secret Generator ==="
echo ""

# Check if key exists
if [ ! -f "$SSH_KEY_PATH" ]; then
    echo "Error: SSH private key not found at $SSH_KEY_PATH"
    echo "Generate one with:"
    echo "  ssh-keygen -t rsa -b 4096 -f $SSH_KEY_PATH -N \"\""
    echo "  ssh-copy-id $NAS_USER@$NAS_HOST"
    exit 1
fi

echo "Using SSH key: $SSH_KEY_PATH"
echo "NAS Host: $NAS_HOST"
echo "NAS User: $NAS_USER"
echo "NAS IQN: $NAS_IQN"
echo ""

# Test SSH connection
echo "Testing SSH connection..."
if ssh -o BatchMode=yes -o ConnectTimeout=5 $NAS_USER@$NAS_HOST "echo OK" &>/dev/null; then
    echo "✓ SSH key authentication working"
else
    echo "✗ SSH key authentication failed"
    echo ""
    echo "Please set up SSH key authentication first:"
    echo "  ssh-copy-id $NAS_USER@$NAS_HOST"
    echo ""
    echo "Or generate a new key:"
    echo "  ssh-keygen -t rsa -b 4096 -f ~/.ssh/id_rsa_nas -N \"\""
    echo "  ssh-copy-id -i ~/.ssh/id_rsa_nas.pub $NAS_USER@$NAS_HOST"
    echo "  export SSH_KEY_PATH=~/.ssh/id_rsa_nas"
    exit 1
fi

# Generate the Secret YAML
OUTPUT_FILE="deploy/nas-credentials-with-key.yaml"

cat > "$OUTPUT_FILE" <<EOF
---
apiVersion: v1
kind: Secret
metadata:
  name: nas-credentials
  namespace: iscsi-provisioner
type: Opaque
stringData:
  NAS_HOST: "$NAS_HOST"
  NAS_USER: "$NAS_USER"
  NAS_IQN: "$NAS_IQN"
  NAS_PRIVATE_KEY: |
$(cat "$SSH_KEY_PATH" | sed 's/^/    /')
EOF

echo ""
echo "✓ Secret generated: $OUTPUT_FILE"
echo ""
echo "To deploy:"
echo "  kubectl create namespace iscsi-provisioner --dry-run=client -o yaml | kubectl apply -f -"
echo "  kubectl apply -f $OUTPUT_FILE"
echo ""
echo "Or update the entire deployment:"
echo "  # First, delete the old password-based secret if it exists"
echo "  kubectl delete secret nas-credentials -n iscsi-provisioner --ignore-not-found"
echo "  # Then apply the new key-based secret"
echo "  kubectl apply -f $OUTPUT_FILE"
echo "  # Deploy the rest"
echo "  kubectl apply -f deploy/manifests.yaml"
echo ""
echo "Security Note: Keep $OUTPUT_FILE secure and do not commit it to version control!"
echo "Add it to .gitignore: echo 'deploy/nas-credentials-with-key.yaml' >> .gitignore"
