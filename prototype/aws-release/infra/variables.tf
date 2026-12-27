variable "account_id" {
  type = string
}

variable "region" {
  type = string
}

variable "project" {
  type    = string
  default = "getspin-proto"
}

variable "routing" {
  type    = string
  default = "spa"

  validation {
    condition     = contains(["spa", "multi_page"], var.routing)
    error_message = "routing must be spa or multi_page."
  }
}
