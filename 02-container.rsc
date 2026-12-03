# ============================================================================
#  AIOPS - STEP 2: container network, REST API user, container itself
#  Tested syntax: RouterOS 7.25.x / RB5009UG+S+ (arm64)
# ----------------------------------------------------------------------------
#  EDIT THE 4 VALUES BELOW BEFORE PASTING THIS SCRIPT.
# ============================================================================

:local disk "disk1"                 # external USB/SSD mount (recommended). Use "flash" only for testing.
:local lanIP "192.168.88.1"         # your router LAN address (for the dashboard NAT rule)
:local rosPass "CHANGE_ME_ROS"      # password for the dedicated REST user
:local uiPass "CHANGE_ME_UI"        # dashboard password
:local image "YOUR_DOCKERHUB/aiops:latest"   # or ghcr.io/USER/aiops:latest

# ----------------------------------------------------------------------------
# 1) Isolated bridge + veth for the container (172.18.0.0/24)
# ----------------------------------------------------------------------------
/interface/bridge/add name=containers comment="AIOPS container network"
/ip/address/add address=172.18.0.1/24 interface=containers comment="AIOPS gateway"
/interface/veth/add name=veth-aiops address=172.18.0.2/24 gateway=172.18.0.1 comment="AIOPS"
/interface/bridge/port/add bridge=containers interface=veth-aiops comment="AIOPS"

# Let the container resolve names through RouterOS DNS
/ip/dns/set allow-remote-requests=yes

# Outbound internet for the container (LLM calls, registry, updates)
/ip/firewall/nat/add chain=srcnat src-address=172.18.0.0/24 action=masquerade comment="AIOPS container internet"

# Allow the container to reach RouterOS services (REST, DNS)
/ip/firewall/filter/add chain=input in-interface=containers action=accept place-before=1 comment="AIOPS container to router"

# ----------------------------------------------------------------------------
# 2) REST API over HTTPS, restricted to the container network
# ----------------------------------------------------------------------------
/certificate/add name=aiops-ca common-name=aiops-ca key-usage=key-cert-sign,crl-sign days-valid=3650
/certificate/sign aiops-ca ca-crl-host=127.0.0.1
/certificate/add name=aiops-cert common-name=aiops.local days-valid=3650
/certificate/sign aiops-cert ca=aiops-ca
/ip/service/set www-ssl disabled=no certificate=aiops-cert port=443 address=172.18.0.0/24

# RouterOS 7.2x splits the web server into parts; make sure REST over HTTPS is
# allowed (enabled by default, kept explicit for hardened routers).
:do { /ip/service/webserver/set rest-secure=yes } on-error={}

# Dedicated least-privilege user (no policy/reboot/sensitive rights)
/user/group/add name=aiops policy=read,write,api,rest-api,test comment="AIOPS platform"
/user/add name=aiops group=aiops password=$rosPass comment="AIOPS platform"

# ----------------------------------------------------------------------------
# 3) Container configuration
# ----------------------------------------------------------------------------
/container/envs/add list=aiops key=ROS_URL value="https://172.18.0.1"
/container/envs/add list=aiops key=ROS_USER value="aiops"
/container/envs/add list=aiops key=ROS_PASS value=$rosPass
/container/envs/add list=aiops key=UI_PASSWORD value=$uiPass
/container/envs/add list=aiops key=LISTEN value=":8080"
/container/envs/add list=aiops key=DATA_DIR value="/data"
/container/envs/add list=aiops key=POLL_SECONDS value="5"
/container/envs/add list=aiops key=PROBE_SECONDS value="10"
# Optional LLM (OpenAI-compatible). Leave empty to use the local engine only.
# /container/envs/add list=aiops key=LLM_ENABLED value="true"
# /container/envs/add list=aiops key=LLM_BASE_URL value="https://api.openai.com/v1"
# /container/envs/add list=aiops key=LLM_API_KEY value="sk-..."
# /container/envs/add list=aiops key=LLM_MODEL value="gpt-4o-mini"

/container/config/set registry-url=https://registry-1.docker.io tmpdir=$disk/tmp memory-high=268435456

# Persistent /data (config, history, logs) on the external disk
/container/mounts/add list=aiops-mount src=$disk/aiops-data dst=/data

/container/add remote-image=$image interface=veth-aiops root-dir=$disk/aiops envlist=aiops mountlists=aiops-mount logging=yes name=aiops comment="AIOPS platform"

# Wait until status is "stopped" (image extracted), then start:
/container/start aiops

# ----------------------------------------------------------------------------
# 4) Expose the dashboard on the LAN (optional but convenient)
# ----------------------------------------------------------------------------
/ip/firewall/nat/add chain=dstnat dst-address=$lanIP dst-port=8080 protocol=tcp action=dst-nat to-addresses=172.18.0.2 to-ports=8080 comment="AIOPS dashboard"

# Open http://$lanIP:8080  (default UI password = $uiPass above)
# ============================================================================
#  ALTERNATIVE: install from a local image file (no registry)
#    podman save aiops:latest > aiops.tar
#    upload aiops.tar to disk1, then:
#    /container/add file=disk1/aiops.tar interface=veth-aiops root-dir=disk1/aiops envlist=aiops
# ============================================================================
