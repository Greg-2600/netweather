variable "location" {
  description = "Azure region for the k3s hosts."
  type        = string
  default     = "northcentralus"
}

variable "resource_group_name" {
  description = "Name of the resource group created for this deployment."
  type        = string
  default     = "netweather-rg"
}

variable "server_vm_size" {
  description = "Azure VM size for the k3s server. Standard_B2ats_v2 is an AMD size covered by the student free allowance."
  type        = string
  default     = "Standard_B2ats_v2"
}

variable "agent_vm_size" {
  description = "Azure VM size for the k3s agent. Standard_B2pts_v2 is an Arm size covered by the student free allowance."
  type        = string
  default     = "Standard_B2pts_v2"
}

variable "agent_count" {
  description = "Number of k3s agent nodes. Set to 0 for a single server node."
  type        = number
  default     = 1

  validation {
    condition     = var.agent_count >= 0 && floor(var.agent_count) == var.agent_count
    error_message = "agent_count must be a whole number, zero or greater."
  }
}

variable "app_node_arch" {
  description = "CPU architecture used in the netweather nodeSelector. The default arm64 matches the Arm agent. Set to an empty string to omit the nodeSelector. The nodeSelector is also omitted when agent_count is 0."
  type        = string
  default     = "arm64"

  validation {
    condition     = var.app_node_arch == "" || can(regex("^[a-z0-9]+$", var.app_node_arch))
    error_message = "app_node_arch must be empty or a lower case architecture such as arm64 or amd64."
  }
}

variable "admin_username" {
  description = "Linux user created on the VMs for SSH access."
  type        = string
  default     = "azureuser"

  validation {
    condition     = !contains(["admin", "root", "test", "user", "administrator"], lower(var.admin_username))
    error_message = "admin_username must not be a reserved name."
  }
}

variable "ssh_public_key" {
  description = "SSH public key for admin_username. Pass the contents of your .pub file, not a private key."
  type        = string

  validation {
    condition     = can(regex("^(ssh-|ecdsa-|sk-)", trimspace(var.ssh_public_key))) && !can(regex("PRIVATE KEY", var.ssh_public_key))
    error_message = "ssh_public_key must be the contents of an OpenSSH .pub file (ssh-, ecdsa-, or sk- security key), not a private key."
  }
}

variable "ssh_allowed_cidr" {
  description = "CIDR block allowed to reach SSH. Required, with no default. Use your own address, for example 203.0.113.10/32. Values that open SSH to every source, such as *, 0.0.0.0/0, or ::/0, are rejected."
  type        = string

  validation {
    condition     = can(cidrhost(var.ssh_allowed_cidr, 0)) && !endswith(var.ssh_allowed_cidr, "/0")
    error_message = "ssh_allowed_cidr must be a single CIDR block such as 203.0.113.10/32, and must not open SSH to every source (*, 0.0.0.0/0, or ::/0)."
  }
}

variable "app_allowed_cidr" {
  description = "Source allowed to reach the netweather HTTP and HTTPS ports. The default * allows every internet source, which a public site needs. Set a CIDR block to restrict access."
  type        = string
  default     = "*"

  validation {
    condition     = var.app_allowed_cidr == "*" || can(cidrhost(var.app_allowed_cidr, 0))
    error_message = "app_allowed_cidr must be * or a single CIDR block such as 203.0.113.0/24."
  }
}

variable "app_http_port" {
  description = "Public HTTP port served by the k3s Traefik Ingress."
  type        = number
  default     = 80

  validation {
    condition     = var.app_http_port >= 1 && var.app_http_port <= 65535 && floor(var.app_http_port) == var.app_http_port
    error_message = "app_http_port must be a whole number between 1 and 65535."
  }
}

variable "app_https_port" {
  description = "Public HTTPS port served by the k3s Traefik Ingress."
  type        = number
  default     = 443

  validation {
    condition     = var.app_https_port >= 1 && var.app_https_port <= 65535 && floor(var.app_https_port) == var.app_https_port
    error_message = "app_https_port must be a whole number between 1 and 65535."
  }
}

variable "ingress_host" {
  description = "Host name served by the Traefik Ingress."
  type        = string
  default     = "netweather.westcountytech.com"

  validation {
    condition     = can(regex("^[A-Za-z0-9.-]+$", var.ingress_host))
    error_message = "ingress_host must be a host name of letters, digits, dots, and hyphens."
  }
}

variable "acme_email" {
  description = "Email address used for the Let's Encrypt ACME account."
  type        = string
  default     = "greg@westcountytech.com"

  validation {
    condition     = can(regex("^[^@[:space:]]+@[^@[:space:]]+[.][^@[:space:]]+$", var.acme_email))
    error_message = "acme_email must be an email address such as ops@example.com."
  }
}

variable "vnet_cidr" {
  description = "CIDR block for the virtual network created for this deployment. It must not overlap k3s_cluster_cidr or k3s_service_cidr."
  type        = string
  default     = "10.240.0.0/16"

  validation {
    condition     = can(cidrhost(var.vnet_cidr, 0))
    error_message = "vnet_cidr must be a CIDR block, for example 10.240.0.0/16."
  }
}

variable "subnet_cidr" {
  description = "CIDR block for the single subnet. It must be inside vnet_cidr and must not overlap k3s_cluster_cidr or k3s_service_cidr."
  type        = string
  default     = "10.240.1.0/24"

  validation {
    condition     = can(cidrhost(var.subnet_cidr, 0))
    error_message = "subnet_cidr must be a CIDR block, for example 10.240.1.0/24."
  }
}

variable "server_private_ip" {
  description = "Static private IP address assigned to the k3s server NIC. Agents use this address to join the cluster. It must be inside subnet_cidr and clear of the k3s pod and service CIDRs."
  type        = string
  default     = "10.240.1.4"

  validation {
    condition     = can(regex("^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$", var.server_private_ip)) && can(cidrhost(format("%s/32", var.server_private_ip), 0))
    error_message = "server_private_ip must be an IPv4 address, for example 10.240.1.4."
  }
}

variable "k3s_cluster_cidr" {
  description = "CIDR block used for k3s pod addresses. It must not overlap vnet_cidr or subnet_cidr."
  type        = string
  default     = "10.42.0.0/16"

  validation {
    condition     = can(cidrhost(var.k3s_cluster_cidr, 0))
    error_message = "k3s_cluster_cidr must be a CIDR block, for example 10.42.0.0/16."
  }
}

variable "k3s_service_cidr" {
  description = "CIDR block used for k3s service addresses. It must not overlap vnet_cidr or subnet_cidr."
  type        = string
  default     = "10.43.0.0/16"

  validation {
    condition     = can(cidrhost(var.k3s_service_cidr, 0))
    error_message = "k3s_service_cidr must be a CIDR block, for example 10.43.0.0/16."
  }
}

variable "public_ip_sku" {
  description = "Public IP SKU. Standard is required for a static IPv4 address on newer subscriptions and is the default. Basic stays accepted so existing values files keep working."
  type        = string
  default     = "Standard"

  validation {
    condition     = contains(["Basic", "Standard"], var.public_ip_sku)
    error_message = "public_ip_sku must be Basic or Standard."
  }
}

variable "root_disk_size_gb" {
  description = "Root disk size in GiB. The default P6 disk is covered by the student free allowance."
  type        = number
  default     = 64

  validation {
    condition     = var.root_disk_size_gb > 0 && floor(var.root_disk_size_gb) == var.root_disk_size_gb
    error_message = "root_disk_size_gb must be a whole number greater than zero."
  }
}

variable "os_disk_storage_account_type" {
  description = "Storage account type for the OS disks."
  type        = string
  default     = "Premium_LRS"

  validation {
    condition     = contains(["Premium_LRS", "StandardSSD_LRS", "Standard_LRS"], var.os_disk_storage_account_type)
    error_message = "os_disk_storage_account_type must be Premium_LRS, StandardSSD_LRS, or Standard_LRS."
  }
}

variable "server_image_sku" {
  description = "Ubuntu 24.04 image SKU for the server. The default server SKU is x86_64."
  type        = string
  default     = "server"
}

variable "agent_image_sku" {
  description = "Ubuntu 24.04 image SKU for the agents. The default server-arm64 SKU matches the Arm B2pts_v2 size."
  type        = string
  default     = "server-arm64"
}

variable "swap_size_mb" {
  description = "Swap file size in MiB created on every node. Set to 0 to skip the swap file."
  type        = number
  default     = 2048

  validation {
    condition     = var.swap_size_mb >= 0 && floor(var.swap_size_mb) == var.swap_size_mb
    error_message = "swap_size_mb must be a whole number of zero or greater."
  }
}

variable "auto_shutdown_enabled" {
  description = "Stop the VMs on a daily schedule to reduce cost. The default keeps the service running."
  type        = bool
  default     = false
}

variable "auto_shutdown_time" {
  description = "Daily shutdown time in HHMM format when auto shutdown is enabled."
  type        = string
  default     = "1900"

  validation {
    condition     = can(regex("^([01][0-9]|2[0-3])[0-5][0-9]$", var.auto_shutdown_time))
    error_message = "auto_shutdown_time must be a 24 hour time in HHMM format, for example 1900."
  }
}

variable "auto_shutdown_timezone" {
  description = "Time zone for the auto shutdown schedule."
  type        = string
  default     = "UTC"

  validation {
    condition     = length(trimspace(var.auto_shutdown_timezone)) > 0
    error_message = "auto_shutdown_timezone must not be empty."
  }
}

variable "netweather_image" {
  description = "GHCR image built from this repository, including the tag. The image is multi arch. Cloud init derives the netweather-tor tag from it, so use a tag and not a digest."
  type        = string
  default     = "ghcr.io/greg-2600/netweather:1.0.1"

  validation {
    condition     = can(regex("^[^[:space:]@]+:[^[:space:]/:@]+$", var.netweather_image))
    error_message = "netweather_image must be an image reference with a tag, for example ghcr.io/greg-2600/netweather:1.0.1, not a digest."
  }
}

variable "manifest_base_url" {
  description = "Base URL for the Kubernetes manifests applied by cloud init at boot. The default follows the main branch. Changing this value changes custom_data, which replaces the server VM."
  type        = string
  default     = "https://raw.githubusercontent.com/Greg-2600/netweather/main/deploy/k8s"

  validation {
    condition     = can(regex("^https://[^[:space:]]+$", var.manifest_base_url))
    error_message = "manifest_base_url must be an https URL without whitespace."
  }
}

variable "tags" {
  description = "Tags applied to every resource that supports tags. Setting this replaces the default map, so include Project and ManagedBy if you want to keep them."
  type        = map(string)
  default = {
    Project   = "netweather"
    ManagedBy = "terraform"
  }
}
