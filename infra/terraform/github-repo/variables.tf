variable "owner" {
  description = "GitHub account that owns the repository."
  type        = string
  default     = "eyelock"
}

variable "repository" {
  description = "Repository name."
  type        = string
  default     = "collective"
}

variable "visibility" {
  description = <<-EOT
    Repository visibility. The repository is public; changing it is a separate, confirmed step
    (README.md, "Changing visibility").
  EOT
  type        = string
  default     = "public"

  validation {
    condition     = contains(["private", "public"], var.visibility)
    error_message = "visibility must be private or public."
  }
}

variable "actions_secrets" {
  description = <<-EOT
    Values for Actions secrets, only needed if Terraform creates one (actions.tf). Normally each
    is set with `gh secret set` and imported, and an existing value is never read back.
  EOT
  type        = map(string)
  sensitive   = true
  default     = {}
}
