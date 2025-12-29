package nas

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"k8s.io/klog/v2"
)

const (
	// Default LUN storage path for UGREEN NAS
	defaultLUNPath = "/volume1/@iscsi/LUN/thick"
	// Default iSCSI port
	iscsiPort = 3260
	// SSH connection timeout
	sshTimeout = 30 * time.Second
)

// LUNInfo contains information about a created LUN
type LUNInfo struct {
	TargetIQN string
	LunID     int32
	Portal    string
	LunPath   string
}

// Client manages SSH connection to NAS and iSCSI operations
type Client struct {
	host       string
	user       string
	baseIQN    string
	sshClient  *ssh.Client
	sshConfig  *ssh.ClientConfig
}

// NewClientWithKey creates a new NAS client using SSH key authentication
func NewClientWithKey(host, user, privateKey, baseIQN string) (*Client, error) {
	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	if err != nil {
		return nil, fmt.Errorf("failed to parse private key: %v", err)
	}

	config := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{
			ssh.PublicKeys(signer),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // TODO: Use proper host key verification in production
		Timeout:         sshTimeout,
	}

	client := &Client{
		host:      host,
		user:      user,
		baseIQN:   baseIQN,
		sshConfig: config,
	}

	// Test connection
	if err := client.connect(); err != nil {
		return nil, fmt.Errorf("failed to connect to NAS: %v", err)
	}

	klog.Infof("Connected to NAS at %s", host)
	return client, nil
}

// NewClientWithPassword creates a new NAS client using password authentication
func NewClientWithPassword(host, user, password, baseIQN string) (*Client, error) {
	config := &ssh.ClientConfig{
		User: user,
		Auth: []ssh.AuthMethod{
			ssh.Password(password),
		},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         sshTimeout,
	}

	client := &Client{
		host:      host,
		user:      user,
		baseIQN:   baseIQN,
		sshConfig: config,
	}

	if err := client.connect(); err != nil {
		return nil, fmt.Errorf("failed to connect to NAS: %v", err)
	}

	klog.Infof("Connected to NAS at %s", host)
	return client, nil
}

func (c *Client) connect() error {
	client, err := ssh.Dial("tcp", fmt.Sprintf("%s:22", c.host), c.sshConfig)
	if err != nil {
		return err
	}
	c.sshClient = client
	return nil
}

func (c *Client) ensureConnected() error {
	if c.sshClient == nil {
		return c.connect()
	}
	// Test connection by creating a simple session
	session, err := c.sshClient.NewSession()
	if err != nil {
		c.sshClient.Close()
		c.sshClient = nil
		return c.connect()
	}
	session.Close()
	return nil
}

func (c *Client) executeCommand(cmd string) (string, error) {
	if err := c.ensureConnected(); err != nil {
		return "", err
	}

	session, err := c.sshClient.NewSession()
	if err != nil {
		return "", fmt.Errorf("failed to create SSH session: %v", err)
	}
	defer session.Close()

	output, err := session.CombinedOutput(cmd)
	if err != nil {
		return string(output), fmt.Errorf("command failed: %v, output: %s", err, output)
	}
	return string(output), nil
}

// CreateLUN creates an iSCSI LUN on the NAS
func (c *Client) CreateLUN(name string, sizeGiB int64) (*LUNInfo, error) {
	klog.Infof("Creating LUN %s with size %d GiB", name, sizeGiB)

	lunDir := fmt.Sprintf("%s/%s", defaultLUNPath, name)
	lunFile := fmt.Sprintf("%s/lun.img", lunDir)
	targetIQN := fmt.Sprintf("%s:%s", c.baseIQN, name)

	// Step 1: Create LUN directory
	cmd := fmt.Sprintf("sudo mkdir -p %s", lunDir)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create LUN directory: %v", err)
	}

	// Step 2: Create LUN file using truncate (instant, sparse file)
	cmd = fmt.Sprintf("sudo truncate -s %dG %s", sizeGiB, lunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create LUN file: %v", err)
	}

	// Step 3: Set permissions
	cmd = fmt.Sprintf("sudo chmod 600 %s", lunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to set LUN file permissions: %v", err)
	}

	// Step 4: Pre-format with ext4 filesystem so Kubernetes can mount it immediately
	cmd = fmt.Sprintf("sudo mkfs.ext4 -F -q %s", lunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to pre-format LUN with ext4 (non-fatal for block mode): %v", err)
		// Don't fail - block mode volumes don't need a filesystem
	}

	// Step 5: Create backstore in targetcli
	backstoreName := strings.ReplaceAll(name, "-", "_")
	cmd = fmt.Sprintf("sudo targetcli /backstores/fileio create %s %s", backstoreName, lunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create backstore: %v", err)
	}

	// Step 6: Create iSCSI target
	cmd = fmt.Sprintf("sudo targetcli /iscsi create %s", targetIQN)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create iSCSI target: %v", err)
	}

	// Step 7: Create LUN in target
	cmd = fmt.Sprintf("sudo targetcli /iscsi/%s/tpg1/luns create /backstores/fileio/%s", targetIQN, backstoreName)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create LUN in target: %v", err)
	}

	// Step 8: Set ACL to allow all initiators (demo_mode)
	cmd = fmt.Sprintf("sudo targetcli /iscsi/%s/tpg1 set attribute authentication=0 demo_mode_write_protect=0 generate_node_acls=1 cache_dynamic_acls=1", targetIQN)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to configure target ACLs: %v", err)
	}

	// Step 9: Save configuration
	cmd = "sudo targetcli saveconfig"
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to save targetcli config (non-fatal): %v", err)
	}

	klog.Infof("Successfully created LUN %s", name)

	return &LUNInfo{
		TargetIQN: targetIQN,
		LunID:     0, // First LUN is always 0
		Portal:    fmt.Sprintf("%s:%d", c.host, iscsiPort),
		LunPath:   lunFile,
	}, nil
}

// DeleteLUN removes an iSCSI LUN from the NAS
func (c *Client) DeleteLUN(name string) error {
	klog.Infof("Deleting LUN %s", name)

	lunDir := fmt.Sprintf("%s/%s", defaultLUNPath, name)
	targetIQN := fmt.Sprintf("%s:%s", c.baseIQN, name)
	backstoreName := strings.ReplaceAll(name, "-", "_")

	// Step 1: Delete iSCSI target (this also removes the LUN mapping)
	cmd := fmt.Sprintf("sudo targetcli /iscsi delete %s 2>/dev/null || true", targetIQN)
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to delete iSCSI target (may not exist): %v", err)
	}

	// Step 2: Delete backstore
	cmd = fmt.Sprintf("sudo targetcli /backstores/fileio delete %s 2>/dev/null || true", backstoreName)
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to delete backstore (may not exist): %v", err)
	}

	// Step 3: Delete LUN files
	cmd = fmt.Sprintf("sudo rm -rf %s", lunDir)
	if _, err := c.executeCommand(cmd); err != nil {
		return fmt.Errorf("failed to delete LUN directory: %v", err)
	}

	// Step 4: Save configuration
	cmd = "sudo targetcli saveconfig"
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to save targetcli config (non-fatal): %v", err)
	}

	klog.Infof("Successfully deleted LUN %s", name)
	return nil
}

// IsConnected checks if the NAS connection is active
func (c *Client) IsConnected() bool {
	if c.sshClient == nil {
		return false
	}
	_, err := c.executeCommand("echo ok")
	return err == nil
}

// SnapshotInfo contains information about a created snapshot
type SnapshotInfo struct {
	SnapshotPath string
	SourcePath   string
	SizeBytes    int64
}

// CreateSnapshot creates a snapshot of a LUN by copying the backing file
func (c *Client) CreateSnapshot(sourcePVName, snapshotName string) (*SnapshotInfo, error) {
	klog.Infof("Creating snapshot %s from source %s", snapshotName, sourcePVName)

	if err := c.ensureConnected(); err != nil {
		return nil, err
	}

	sourceLunFile := fmt.Sprintf("%s/%s/lun.img", defaultLUNPath, sourcePVName)
	snapshotDir := fmt.Sprintf("%s/%s", defaultLUNPath, snapshotName)
	snapshotFile := fmt.Sprintf("%s/lun.img", snapshotDir)

	// Step 1: Check source exists
	cmd := fmt.Sprintf("test -f %s && echo exists", sourceLunFile)
	output, err := c.executeCommand(cmd)
	if err != nil || !strings.Contains(output, "exists") {
		return nil, fmt.Errorf("source LUN %s does not exist", sourcePVName)
	}

	// Step 2: Create snapshot directory
	cmd = fmt.Sprintf("sudo mkdir -p %s", snapshotDir)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create snapshot directory: %v", err)
	}

	// Step 3: Copy the LUN file (use reflink if supported for COW, fallback to cp)
	// Try reflink first (fast, COW), fall back to regular copy
	cmd = fmt.Sprintf("sudo cp --reflink=auto %s %s", sourceLunFile, snapshotFile)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to copy LUN file: %v", err)
	}

	// Step 4: Get snapshot size
	cmd = fmt.Sprintf("sudo stat -c%%s %s", snapshotFile)
	output, err = c.executeCommand(cmd)
	if err != nil {
		return nil, fmt.Errorf("failed to get snapshot size: %v", err)
	}
	var sizeBytes int64
	fmt.Sscanf(strings.TrimSpace(output), "%d", &sizeBytes)

	klog.Infof("Successfully created snapshot %s (size: %d bytes)", snapshotName, sizeBytes)
	return &SnapshotInfo{
		SnapshotPath: snapshotFile,
		SourcePath:   sourceLunFile,
		SizeBytes:    sizeBytes,
	}, nil
}

// DeleteSnapshot deletes a snapshot
func (c *Client) DeleteSnapshot(snapshotName string) error {
	klog.Infof("Deleting snapshot %s", snapshotName)

	if err := c.ensureConnected(); err != nil {
		return err
	}

	snapshotDir := fmt.Sprintf("%s/%s", defaultLUNPath, snapshotName)

	// Delete snapshot directory and files
	cmd := fmt.Sprintf("sudo rm -rf %s", snapshotDir)
	if _, err := c.executeCommand(cmd); err != nil {
		return fmt.Errorf("failed to delete snapshot: %v", err)
	}

	klog.Infof("Successfully deleted snapshot %s", snapshotName)
	return nil
}

// RestoreSnapshot creates a new LUN from a snapshot
func (c *Client) RestoreSnapshot(snapshotName, newPVName string, sizeGiB int64) (*LUNInfo, error) {
	klog.Infof("Restoring snapshot %s to new LUN %s", snapshotName, newPVName)

	if err := c.ensureConnected(); err != nil {
		return nil, err
	}

	snapshotFile := fmt.Sprintf("%s/%s/lun.img", defaultLUNPath, snapshotName)
	newLunDir := fmt.Sprintf("%s/%s", defaultLUNPath, newPVName)
	newLunFile := fmt.Sprintf("%s/lun.img", newLunDir)
	targetIQN := fmt.Sprintf("%s:%s", c.baseIQN, newPVName)
	backstoreName := strings.ReplaceAll(newPVName, "-", "_")

	// Step 1: Check snapshot exists
	cmd := fmt.Sprintf("test -f %s && echo exists", snapshotFile)
	output, err := c.executeCommand(cmd)
	if err != nil || !strings.Contains(output, "exists") {
		return nil, fmt.Errorf("snapshot %s does not exist", snapshotName)
	}

	// Step 2: Create new LUN directory
	cmd = fmt.Sprintf("sudo mkdir -p %s", newLunDir)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create LUN directory: %v", err)
	}

	// Step 3: Copy snapshot to new LUN
	cmd = fmt.Sprintf("sudo cp --reflink=auto %s %s", snapshotFile, newLunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to copy snapshot: %v", err)
	}

	// Step 4: Resize if needed (expand to requested size)
	cmd = fmt.Sprintf("sudo truncate -s %dG %s", sizeGiB, newLunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to resize LUN (non-fatal): %v", err)
	}

	// Step 5: Create backstore
	cmd = fmt.Sprintf("sudo targetcli /backstores/fileio create %s %s", backstoreName, newLunFile)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create backstore: %v", err)
	}

	// Step 6: Create iSCSI target
	cmd = fmt.Sprintf("sudo targetcli /iscsi create %s", targetIQN)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create iSCSI target: %v", err)
	}

	// Step 7: Create LUN mapping
	cmd = fmt.Sprintf("sudo targetcli /iscsi/%s/tpg1/luns create /backstores/fileio/%s", targetIQN, backstoreName)
	if _, err := c.executeCommand(cmd); err != nil {
		return nil, fmt.Errorf("failed to create LUN mapping: %v", err)
	}

	// Step 8: Set ACL to allow all initiators
	cmd = fmt.Sprintf("sudo targetcli /iscsi/%s/tpg1 set attribute authentication=0 generate_node_acls=1 demo_mode_write_protect=0", targetIQN)
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to set TPG attributes: %v", err)
	}

	// Step 9: Save configuration
	cmd = "sudo targetcli saveconfig"
	if _, err := c.executeCommand(cmd); err != nil {
		klog.Warningf("Failed to save targetcli config: %v", err)
	}

	klog.Infof("Successfully restored snapshot %s to LUN %s", snapshotName, newPVName)
	return &LUNInfo{
		TargetIQN: targetIQN,
		LunID:     0,
		Portal:    fmt.Sprintf("%s:%d", c.host, iscsiPort),
		LunPath:   newLunFile,
	}, nil
}

// Close closes the SSH connection
func (c *Client) Close() error {
	if c.sshClient != nil {
		return c.sshClient.Close()
	}
	return nil
}
