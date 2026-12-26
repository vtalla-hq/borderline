variable "name" {
  description = "Prefix for resource names."
  type        = string
  default     = "borderline"
}

variable "region" {
  description = "AWS region. The default is in Canada."
  type        = string
  default     = "ca-central-1"
}

variable "instance_type" {
  description = "Only small types are accepted, to limit the bill."
  type        = string
  default     = "t3.small"
  validation {
    condition     = contains(["t3.small", "t3.medium"], var.instance_type)
    error_message = "Use t3.small or t3.medium."
  }
}

variable "disk_gb" {
  description = "Root disk size."
  type        = number
  default     = 20
  validation {
    condition     = var.disk_gb >= 10 && var.disk_gb <= 40
    error_message = "Use 10 to 40 GB."
  }
}

variable "k3s_version" {
  description = "k3s release tag. Change k3s_install_sha256 with it."
  type        = string
  default     = "v1.37.4+k3s1"
}

variable "k3s_install_sha256" {
  description = "SHA-256 of install.sh at that tag."
  type        = string
  default     = "ed01f89fd977bf20ac1516bbebf8370bf3ddbaa55dac8aba610956a4c78cc00b"
}

variable "budget_alert_email" {
  description = "Who gets the budget emails. No default, so it can't be forgotten."
  type        = string
  validation {
    condition     = can(regex("^[^@ ]+@[^@ ]+$", var.budget_alert_email))
    error_message = "Give one email address."
  }
}

variable "monthly_budget_usd" {
  description = "Emails go out at 50% spent and when the forecast passes 100%."
  type        = number
  default     = 10
  validation {
    condition     = var.monthly_budget_usd > 0 && var.monthly_budget_usd <= 50
    error_message = "Keep it above 0 and at most 50 USD."
  }
}
