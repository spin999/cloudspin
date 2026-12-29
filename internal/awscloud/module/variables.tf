variable "account_id" {
  type = string
}

variable "region" {
  type = string
}

variable "project" {
  type = string
}

variable "routing" {
  type = string

  validation {
    condition     = contains(["spa", "multi_page"], var.routing)
    error_message = "routing must be spa or multi_page."
  }
}

variable "hashed_pattern" {
  type = string
}

variable "bundle_pattern" {
  type = string
}

variable "ordinary_pattern" {
  type = string
}
