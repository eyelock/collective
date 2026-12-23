# Variables for the GitHub integration repos module.
# All have safe defaults for the c0 demo collective; override via
# -var / TF_VAR_* / a gitignored *.tfvars for other deployments.

variable "org" {
  description = "GitHub organisation that owns the repos."
  type        = string
  default     = "eyelock"
}

variable "github_token" {
  description = "GitHub fine-grained PAT with repo + admin:repo_hook permissions. Prefer GITHUB_TOKEN env var — this variable is the local fallback."
  type        = string
  sensitive   = true
  default     = null
}

variable "collective_slug" {
  description = "Collective identifier (e.g. c0, c1). Used as the prefix in all per-collective repo names."
  type        = string
  default     = "c0"
}

variable "default_visibility" {
  description = "Repo visibility applied to every repo in the manifest. private (default) keeps demo data off the public index."
  type        = string
  default     = "private"

  validation {
    condition     = contains(["private", "public", "internal"], var.default_visibility)
    error_message = "visibility must be private, public, or internal."
  }
}
