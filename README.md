# iSCSI NAS Dynamic Storage Provisioner for UGREEN NAS

An OpenShift operator that provides **automatic dynamic provisioning** of iSCSI storage volumes from **UGREEN NAS devices** for Red Hat OpenShift clusters.

[![License](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![OpenShift](https://img.shields.io/badge/OpenShift-4.14+-red.svg)](https://www.redhat.com/en/technologies/cloud-computing/openshift)
[![UGREEN NAS](https://img.shields.io/badge/UGREEN-NAS-green.svg)](https://www.ugreen.com/)
---
## Overview

This operator is specifically designed for **UGREEN NAS devices** (DXP2800, DXP4800, DXP6800, DXP8800) running UGOS. It watches for PersistentVolumeClaim (PVC) requests in your OpenShift cluster and automatically:

1. **Connects to your UGREEN NAS** via secure SSH (using key-based authentication)
2. **Creates an iSCSI LUN** on the UGREEN NAS with the requested size
3. **Configures the iSCSI target** using `targetcli` (automatically installed if needed)
4. **Creates a PersistentVolume** that references the new iSCSI LUN
5. **Binds the PV to the PVC** automatically
6. **Supports VolumeSnapshots** for backup and VM cloning
7. **Supports both Block and Filesystem** volume modes
8. **Cleans up** the iSCSI LUN when the PVC is deleted

**No manual intervention required** - just create a PVC and the storage appears!


## Architecture

The operator consists of the following components:

### Components

**1. Provisioner Controller**
- Watches for PersistentVolumeClaim (PVC) creation events
- Filters PVCs by StorageClass provisioner name
- Connects to UGREEN NAS via SSH
- Creates iSCSI LUNs using `targetcli`
- Creates PersistentVolume with iSCSI configuration
- Supports both **Filesystem** and **Block** volumeModes
- Binds PV to PVC automatically

**2. PV Controller**
- Watches for PersistentVolume deletion events
- Adds finalizers to PVs to prevent premature deletion
- Connects to UGREEN NAS when PV is being deleted
- Removes iSCSI target and backstore
- Deletes LUN files from NAS storage
- Removes finalizer to allow PV deletion

**3. Snapshot Controller**
- Watches for VolumeSnapshot creation events
- Creates snapshots on the NAS using copy-on-write
- Creates VolumeSnapshotContent resources
- Supports restoring PVCs from snapshots
- Enables VM cloning via VirtualMachineClone

**4. NAS Client**
- Manages SSH connection to UGREEN NAS
- Executes commands via SSH session
- Implements iSCSI LUN lifecycle operations
- Implements snapshot create/delete/restore operations
- Handles SSH key authentication
- Automatically reconnects if connection drops

**5. StorageClass**
- Defines the provisioner identifier: `iscsi-nas.storage.openshift.io`
- Specifies default parameters (fsType, reclaimPolicy)
- Can be set as default StorageClass for automatic provisioning
---

## Prerequisites

### OpenShift Cluster

- Red Hat OpenShift 4.14 or later
- Cluster admin permissions (for ClusterRole creation)
- `oc` CLI tool installed and logged in

### NAS Device Requirements
- UGREEN NAS devices (DXP2800, DXP4800, DXP6800, DXP8800) running UGOS
- SSH access enabled
- `targetcli` or `tgtadm` installed
- iSCSI target service running (`rtslib-fb-targetctl` or `target`)
- Storage path: `/volumeX/@iscsi/LUN/thick/` (adjust as needed)
- Port 3260 (iSCSI) open and accessible from worker nodes
- Port 22 (SSH) accessible from operator pod

### Tools Required for Deployment

- `oc` CLI tool (required) - [Install OpenShift CLI](https://docs.openshift.com/container-platform/latest/cli_reference/openshift_cli/getting-started-cli.html)
- `ssh-keygen` (for generating SSH keys)
- Network connectivity between OpenShift cluster and NAS

---

## Installation

### Clone the Repository

First, get a local copy of the project:

```bash
git clone https://github.com/jim-coyne/ugreen-iscsi-provisioner.git
```

```bash
cd ugreen-iscsi-provisioner
```

### Step 1: UGREEN NAS Configuration

UGREEN NAS devices come pre-configured with iSCSI support, but you need to verify and configure the setup.

#### 1.1 Verify and Install targetcli

SSH to your UGREEN NAS:

```bash
ssh your-username@ugreen-nas-ip
```

Check if `targetcli` is installed:

```bash
which targetcli
targetcli --version
```

**If targetcli is NOT installed**, install it (UGREEN NAS uses Debian-based UGOS):

```bash
# Update package list
sudo apt-get update

# Install targetcli and dependencies
sudo apt-get install -y targetcli-fb

# Verify installation
targetcli --version
```

#### 1.2 Enable and Verify iSCSI Services

Check that iSCSI services are running (usually enabled by default on UGREEN NAS):

```bash
systemctl status rtslib-fb-targetctl
systemctl status targetclid
```

If not running, enable them:

```bash
sudo systemctl enable rtslib-fb-targetctl
sudo systemctl start rtslib-fb-targetctl
sudo systemctl enable targetclid
sudo systemctl start targetclid
```

#### 1.3 Verify LUN Directory

UGREEN NAS automatically creates the iSCSI directory structure:

```bash
ls -la /volume1/@iscsi/LUN/
```

You should see a `thick` directory. If not present, create it:

```bash
sudo mkdir -p /volume1/@iscsi/LUN/thick
sudo chmod 755 /volume1/@iscsi/LUN/thick
```

**Important**: UGREEN NAS enforces the `/volume1/@iscsi/LUN/thick/` path structure. Do not change this path.

#### 1.4 Verify Firewall (Optional)

UGREEN NAS typically has firewall disabled or pre-configured for iSCSI. Verify port 3260 is accessible:

```bash
# Check if firewall is active
sudo ufw status

# If active, ensure iSCSI port is open
sudo ufw allow 3260/tcp
```

#### 1.5 Verify targetcli Works

```bash
sudo targetcli ls
```

You should see the iSCSI target tree structure.

#### 1.6 Automated Setup Script

Alternatively, use the provided script (run on the UGREEN NAS):

```bash
# On your workstation
scp scripts/configure-nas.sh user@ugreen-nas-ip:~

# On the UGREEN NAS
ssh user@ugreen-nas-ip
sudo bash configure-nas.sh
```

**Note**: The script is optimized for UGREEN NAS (Debian-based UGOS) and will automatically install `targetcli` if not present.

---

### Step 2: SSH Key Setup

The operator uses SSH key authentication to connect to the NAS securely without passwords.

#### 2.1 Generate SSH Key Pair (if you don't have one)

On your workstation:

```bash
ssh-keygen -t rsa -b 4096 -C "iscsi-provisioner" -f ~/.ssh/iscsi_nas_key
```

This creates:
- Private key: `~/.ssh/iscsi_nas_key`
- Public key: `~/.ssh/iscsi_nas_key.pub`

#### 2.2 Copy Public Key to UGREEN NAS

```bash
# Method 1: Using ssh-copy-id
ssh-copy-id -i ~/.ssh/iscsi_nas_key.pub user@ugreen-nas-ip

# Method 2: Manual copy
cat ~/.ssh/iscsi_nas_key.pub | ssh user@ugreen-nas-ip "mkdir -p ~/.ssh && cat >> ~/.ssh/authorized_keys && chmod 600 ~/.ssh/authorized_keys"
```

#### 2.3 Test SSH Key Authentication

```bash
ssh -i ~/.ssh/iscsi_nas_key -o PreferredAuthentications=publickey user@ugreen-nas-ip "hostname"
```

You should see your UGREEN NAS hostname (e.g., "DXP4800").

---

### Step 3: Passwordless Sudo Configuration

The operator needs to run privileged commands (`targetcli`, `dd`, `rm`) on the NAS without password prompts. Security is maintained by limiting which commands are allowed.

**Why Is It Safe?**

- Only specific commands are allowed (not all commands)
- The SSH key controls access (operator must authenticate first)
- Limited to one specific user
- Auditable via system logs

#### 3.2 Configure Passwordless Sudo

SSH to the UGREEN NAS and create the sudoers file:

```bash
sudo visudo -f /etc/sudoers.d/iscsi-provisioner
```

Add this content (replace `your-username` with your actual UGREEN NAS username):

```
# iSCSI NAS Provisioner - Passwordless sudo for specific commands
# Created for UGREEN NAS iSCSI provisioner

# Replace 'your-username' with your actual NAS username
your-username ALL=(ALL) NOPASSWD: /usr/bin/targetcli
your-username ALL=(ALL) NOPASSWD: /usr/bin/targetcli *
your-username ALL=(ALL) NOPASSWD: /usr/bin/dd
your-username ALL=(ALL) NOPASSWD: /usr/bin/dd *
your-username ALL=(ALL) NOPASSWD: /usr/bin/mkdir
your-username ALL=(ALL) NOPASSWD: /usr/bin/mkdir *
your-username ALL=(ALL) NOPASSWD: /usr/bin/rm
your-username ALL=(ALL) NOPASSWD: /usr/bin/rm *
your-username ALL=(ALL) NOPASSWD: /usr/bin/chmod
your-username ALL=(ALL) NOPASSWD: /usr/bin/chmod *
your-username ALL=(ALL) NOPASSWD: /usr/bin/fallocate
your-username ALL=(ALL) NOPASSWD: /usr/bin/fallocate *
```

Save and exit (`:wq` in vi/vim). The `visudo` command validates syntax automatically.

#### 3.3 Verify Passwordless Sudo

Test that it works:

```bash
# From your workstation
ssh user@nas-ip "sudo -n targetcli ls"
```

If configured correctly:
- ✅ You should see the targetcli output
- ✅ No password prompt should appear

If it fails:
- ❌ You'll see: `sudo: a password is required`
- Check the sudoers file for syntax errors
- Verify the username matches exactly

#### 3.4 Security Best Practices for Sudo

1. **Use Full Paths**: Always specify full command paths (`/usr/bin/targetcli`, not `targetcli`)
2. **Specific Commands Only**: Don't use `ALL` for commands - list each one explicitly
3. **Single Purpose User**: Consider creating a dedicated user just for the provisioner
4. **Audit Logs**: Monitor `/var/log/auth.log` or `/var/log/secure` for sudo usage
5. **Regular Review**: Periodically review and update the sudoers configuration

---

### Step 4: Deploy the Operator

#### 4.1 Run Pre-flight Checks

```bash
./scripts/preflight-check.sh
```

This automatically checks:
- ✓ OpenShift CLI and login status
- ✓ Cluster permissions
- ✓ UGREEN NAS connectivity (ping, SSH, iSCSI port)
- ✓ Worker nodes readiness

**Note**: Run this from your local machine where you have `oc` CLI installed and are logged into OpenShift.

#### 4.2 Build and Deploy the Operator

The operator image is built directly on OpenShift using a BuildConfig. No local container tools (Docker/Podman) are required.

**How the Build Works:**
- OpenShift uploads your local source code (including the `Dockerfile`) to the cluster
- The build runs on OpenShift using the `Dockerfile` in the project root
- Base images are pulled from Red Hat's container registry (`registry.access.redhat.com`)
- The resulting operator image is stored in OpenShift's internal registry as an ImageStream

**Step 1:** Create the namespace and BuildConfig
```bash
oc new-project iscsi-provisioner
```



Create a BuildConfig for binary builds
```bash
oc new-build --name=iscsi-nas-provisioner \
  --binary \
  --strategy=docker \
  -n iscsi-provisioner
```

**Step 2:** Start the build from local source

From the project root directory (uploads Dockerfile and source to OpenShift)
```bash
oc start-build iscsi-nas-provisioner \
  --from-dir=. \
  --follow \
  -n iscsi-provisioner
```

**Step 3:** Verify the image was built
```bash
oc get imagestream iscsi-nas-provisioner -n iscsi-provisioner
```

**Step 4:** Deploy the operator
```bash
oc apply -f deploy/manifests.yaml
```

The deployment uses an OpenShift ImageStream trigger that automatically resolves the image from the internal registry.

**Rebuilding After Code Changes**

To rebuild after making changes:
```bash
# Rebuild from local source
oc start-build iscsi-nas-provisioner --from-dir=. --follow -n iscsi-provisioner
```

The ImageStream trigger automatically updates the deployment when the new image is available.

#### 4.3 Verify Deployment

**Step 1** Check operator pod

```bash
oc get pods -n iscsi-provisioner
```
```bash
oc logs -f deployment/iscsi-provisioner -n iscsi-provisioner
```

**Step 2** Check StorageClass

```bash
oc get storageclass iscsi-nas
```

**Step 3** Check RBAC resources

```bash
oc get clusterrole iscsi-provisioner
```
```bash
oc get clusterrolebinding iscsi-provisioner
```

**Expected output:**

```bash
NAME                               READY   STATUS    RESTARTS   AGE
iscsi-provisioner-xxxxxxxxx-xxxxx  1/1     Running   0          2m
```
---

## Deployment Options

### Development Environment

**For testing and development:**

```bash
# Deploy with development settings
oc apply -k deploy/overlays/development/
```

**Development features:**
- Single replica (faster iteration)
- Debug logging enabled
- Lower resource limits (50m CPU, 64Mi RAM)
- Leader election disabled
- Uses `latest` image tag
- Deploys to `iscsi-provisioner-dev` namespace

### Production Environment

**For production clusters with high availability:**

```bash
# Deploy with production settings
oc apply -k deploy/overlays/production/
```

**Production features:**
- 2 replicas for high availability
- Enhanced resources (1 CPU, 1Gi RAM)
- Startup probe for slow NAS connections
- Production-grade health checks
- Topology spread across zones/nodes
- PodDisruptionBudget (minAvailable: 1)
---

### StorageClass Configuration

The operator includes a default StorageClass. You can customize it:

```yaml
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: iscsi-nas
  annotations:
    storageclass.kubernetes.io/is-default-class: "true"  # Set as default
provisioner: iscsi-nas.storage.openshift.io
parameters:
  fsType: ext4                    # Filesystem type: ext4, xfs, etc.
reclaimPolicy: Delete             # Delete or Retain
volumeBindingMode: Immediate      # Immediate or WaitForFirstConsumer
allowVolumeExpansion: false       # Volume expansion not yet supported
```

**Parameters:**

- `fsType`: Filesystem to format the volume with (default: `ext4`)
  - Options: `ext4`, `xfs`, `ext3`
- `reclaimPolicy`: What happens when PVC is deleted
  - `Delete`: LUN is deleted from NAS (default)
  - `Retain`: LUN is kept on NAS (manual cleanup required)
- `volumeBindingMode`: When to provision the volume
  - `Immediate`: Provision immediately when PVC is created
  - `WaitForFirstConsumer`: Wait until pod using PVC is scheduled
- `allowVolumeExpansion`: Enable volume resizing (not yet implemented)

---

## Basic Usage

### Creating a PersistentVolumeClaim

#### Using the OpenShift Web Console (GUI)

1. Navigate to **Storage** → **PersistentVolumeClaims**
2. Select your project from the dropdown
3. Click **Create PersistentVolumeClaim**
4. Fill in the form:
   - **StorageClass**: Select `iscsi-nas`
   - **PersistentVolumeClaim name**: Enter a name (e.g., `my-app-data`)
   - **Access mode**: Select `Single User (RWO)`
   - **Size**: Enter the desired size (e.g., `10 GiB`)
5. Click **Create**
6. Watch the **Status** change from `Pending` to `Bound`

#### Using the CLI

Create a PVC to request storage:

```yaml
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: my-app-data
  namespace: my-namespace
spec:
  accessModes:
    - ReadWriteOnce
  resources:
    requests:
      storage: 10Gi
  storageClassName: iscsi-nas  # Use the iSCSI provisioner
```

Apply it:

```bash
oc apply -f my-pvc.yaml
```

Watch it get provisioned:

```bash
oc get pvc my-app-data -w
```

Output:
```
NAME          STATUS    VOLUME                                     CAPACITY   ACCESS MODES   STORAGECLASS   AGE
my-app-data   Pending                                                                        iscsi-nas      0s
my-app-data   Bound     pvc-abc123-def456-ghi789-jkl012-mno345    10Gi       RWO            iscsi-nas      3s
```

### Setting as Default StorageClass

To make `iscsi-nas` the default StorageClass:

#### Using the OpenShift Web Console (GUI)

1. Navigate to **Storage** → **StorageClasses**
2. Click on `iscsi-nas` to open its details
3. Click **Actions** → **Edit StorageClass**
4. In the YAML editor, add or modify the annotation:
   ```yaml
   metadata:
     annotations:
       storageclass.kubernetes.io/is-default-class: "true"
   ```
5. Click **Save**
6. If another StorageClass was previously default, repeat the process to set its annotation to `"false"`

**Alternative GUI method:**
1. Navigate to **Storage** → **StorageClasses**
2. Click the three-dot menu (⋮) next to `iscsi-nas`
3. Select **Edit annotations**
4. Add: `storageclass.kubernetes.io/is-default-class` = `true`
5. Click **Save**

#### Method 1: Edit Manifest Before Deployment

In `deploy/manifests.yaml`:

```yaml
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: iscsi-nas
  annotations:
    storageclass.kubernetes.io/is-default-class: "true"  # Add this line
```

#### Method 2: Patch Existing StorageClass

```bash
# Set iscsi-nas as default
oc patch storageclass iscsi-nas -p '{"metadata": {"annotations":{"storageclass.kubernetes.io/is-default-class":"true"}}}'

# Remove default from other StorageClasses (if needed)
oc patch storageclass old-default -p '{"metadata": {"annotations":{"storageclass.kubernetes.io/is-default-class":"false"}}}'
```

#### Method 3: Using oc annotate

```bash
# Set as default
oc annotate storageclass iscsi-nas storageclass.kubernetes.io/is-default-class=true

# Remove from others
oc annotate storageclass old-default storageclass.kubernetes.io/is-default-class-
```

#### Verify Default StorageClass

```bash
oc get storageclass
```

Output (note the `(default)` marker):
```
NAME                  PROVISIONER                         RECLAIMPOLICY   VOLUMEBINDINGMODE   AGE
iscsi-nas (default)   iscsi-nas.storage.openshift.io      Delete          Immediate           5m
gp2                   kubernetes.io/aws-ebs               Delete          WaitForFirst...     30d
```

When a StorageClass is set as default:
- PVCs without `storageClassName` will use it automatically
- Users don't need to specify the StorageClass explicitly

### Using in Pods

Create a pod that uses the PVC:

```yaml
apiVersion: v1
kind: Pod
metadata:
  name: my-app
  namespace: my-namespace
spec:
  containers:
    - name: app
      image: nginx:latest
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      persistentVolumeClaim:
        claimName: my-app-data  # Reference the PVC
```

Apply it:

```bash
oc apply -f my-pod.yaml
```

Verify the volume is mounted:

```bash
oc exec my-app -- df -h /data
```

Output:
```
Filesystem      Size  Used Avail Use% Mounted on
/dev/sda         10G   33M  9.5G   1% /data
```
---

## OpenShift Virtualization Configuration

This operator is optimized for OpenShift Virtualization (KubeVirt) VM workloads. iSCSI block storage provides excellent performance for VM disks.

### Setup

**Step 1: Configure CDI scratch space**
```bash
oc patch cdi cdi --type merge -p '{
  "spec": {
    "config": {
      "scratchSpaceStorageClass": "iscsi-nas"
    }
  }
}'
```

**Step 2: Configure StorageProfile for block mode**
```bash
oc patch storageprofile iscsi-nas --type merge -p '{
  "spec": {
    "claimPropertySets": [{
      "accessModes": ["ReadWriteOnce"],
      "volumeMode": "Block"
    }]
  }
}'
```

**Step 3: Set as default for virtualization**
```bash
oc annotate storageprofile iscsi-nas \
  storageclass.kubevirt.io/is-default-virt-class=true --overwrite
```

### Creating VMs with iSCSI Storage

#### Using the OpenShift Web Console (GUI)

1. Navigate to **Virtualization** → **VirtualMachines**
2. Click **Create VirtualMachine**
3. Select a template or boot source
4. Under **Storage**, the disk will automatically use `iscsi-nas`
5. Verify the **StorageClass** shows `iscsi-nas`
6. Complete the wizard and click **Create**

#### Using the CLI

Create a DataVolume for the VM disk:

```yaml
apiVersion: cdi.kubevirt.io/v1beta1
kind: DataVolume
metadata:
  name: rhel9-vm-disk
  namespace: my-vms
spec:
  storage:
    storageClassName: iscsi-nas
    accessModes:
      - ReadWriteOnce
    volumeMode: Block
    resources:
      requests:
        storage: 50Gi
  source:
    registry:
      url: docker://registry.redhat.io/rhel9/rhel-guest-image
```

Reference in VirtualMachine:

```yaml
apiVersion: kubevirt.io/v1
kind: VirtualMachine
metadata:
  name: rhel9-vm
  namespace: my-vms
spec:
  running: true
  template:
    spec:
      domain:
        devices:
          disks:
            - name: rootdisk
              disk:
                bus: virtio
        resources:
          requests:
            memory: 4Gi
            cpu: 2
      volumes:
        - name: rootdisk
          dataVolume:
            name: rhel9-vm-disk
```

### Verify VM Storage Configuration

```bash
# Check which StorageClass VMs are using
oc get dv -A -o custom-columns='NAMESPACE:.metadata.namespace,NAME:.metadata.name,STORAGE:.spec.storage.storageClassName'

# Check StorageProfile configuration
oc get storageprofile iscsi-nas -o yaml

# Verify default virtualization StorageClass
oc get storageprofile -o custom-columns='NAME:.metadata.name,VIRT-DEFAULT:.metadata.annotations.storageclass\.kubevirt\.io/is-default-virt-class'
```

### Configure as Default Boot Volume Storage

To make `iscsi-nas` the default StorageClass for VM boot volumes (golden images and templates):

#### Using the OpenShift Web Console (GUI)

1. Navigate to **Virtualization** → **Bootable volumes**
2. Click **Add volume** or select an existing boot volume
3. For new volumes, select `iscsi-nas` as the StorageClass
4. For templates, navigate to **Virtualization** → **Templates**
5. Edit the template and update the disk StorageClass to `iscsi-nas`

#### Using the CLI

**Set boot source StorageClass for VM templates:**

```bash
# Patch the common templates to use iscsi-nas for boot volumes
oc patch -n openshift \
  $(oc get datavolume -n openshift -o name | head -1) \
  --type merge -p '{
    "spec": {
      "storage": {
        "storageClassName": "iscsi-nas"
      }
    }
  }'
```

**Configure CDI to use iscsi-nas for all imports:**

```bash
oc patch cdi cdi --type merge -p '{
  "spec": {
    "config": {
      "scratchSpaceStorageClass": "iscsi-nas",
      "uploadProxyURLOverride": null
    }
  }
}'
```

### Migrating Existing Volumes from Local Storage

To move existing VM disks from local storage (LVM) to iSCSI storage:

#### Method 1: Clone via OpenShift Web Console (GUI)

1. Navigate to **Virtualization** → **VirtualMachines**
2. **Stop the VM** (Actions → Stop)
3. Go to the **Disks** tab
4. Click the disk's three-dot menu (⋮) → **Clone**
5. In the clone dialog:
   - Enter a new name for the cloned disk
   - Select `iscsi-nas` as the **StorageClass**
   - Click **Clone**
6. Wait for the clone to complete (Status: Succeeded)
7. Edit the VM and swap the disk:
   - Remove the old local storage disk
   - Add the new cloned disk from iSCSI
8. Start the VM

#### Method 2: Clone via CLI

**Step 1: Identify existing volumes on local storage**

```bash
# List all DataVolumes and their StorageClass
oc get dv -A -o custom-columns='NAMESPACE:.metadata.namespace,NAME:.metadata.name,STORAGE:.spec.storage.storageClassName,PHASE:.status.phase'

# List PVCs used by VMs on local storage (e.g., lvms-vg1)
oc get pvc -A -o custom-columns='NAMESPACE:.metadata.namespace,NAME:.metadata.name,STORAGE:.spec.storageClassName,SIZE:.spec.resources.requests.storage' | grep -E "lvms|local"
```

**Step 2: Stop the VM**

```bash
# Stop the VM before migrating its disk
oc patch vm <vm-name> -n <namespace> --type merge -p '{"spec":{"running":false}}'
```

**Step 3: Clone the DataVolume to iSCSI storage**

```yaml
apiVersion: cdi.kubevirt.io/v1beta1
kind: DataVolume
metadata:
  name: <vm-name>-disk-iscsi
  namespace: <namespace>
spec:
  storage:
    storageClassName: iscsi-nas
    accessModes:
      - ReadWriteOnce
    volumeMode: Block
    resources:
      requests:
        storage: 50Gi  # Match original size
  source:
    pvc:
      namespace: <namespace>
      name: <original-pvc-name>  # The PVC to clone from
```

Apply:
```bash
oc apply -f clone-dv.yaml

# Watch the clone progress
oc get dv <vm-name>-disk-iscsi -n <namespace> -w
```

**Step 4: Update the VM to use the new disk**

```bash
# Edit the VM and replace the dataVolume reference
oc edit vm <vm-name> -n <namespace>
```

Change the volumes section:
```yaml
volumes:
  - name: rootdisk
    dataVolume:
      name: <vm-name>-disk-iscsi  # New cloned disk
```

**Step 5: Start the VM and verify**

```bash
# Start the VM
oc patch vm <vm-name> -n <namespace> --type merge -p '{"spec":{"running":true}}'

# Verify it's running with the new storage
oc get vmi <vm-name> -n <namespace>
oc get pvc -n <namespace> | grep <vm-name>
```
