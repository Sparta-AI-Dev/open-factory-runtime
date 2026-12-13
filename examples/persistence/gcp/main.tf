terraform {
  required_version = ">= 1.6"
  required_providers {
    google = { source = "hashicorp/google", version = "~> 6.0" }
  }
}
variable "name" { type = string }
variable "project" { type = string }
variable "network" { type = string }
variable "region" { default = "us-central1" }
provider "google" { project = var.project }
resource "google_sql_database_instance" "state" {
  name                = var.name
  region              = var.region
  database_version    = "POSTGRES_16"
  deletion_protection = true
  settings {
    tier = "db-f1-micro"
    ip_configuration {
      ipv4_enabled    = false
      private_network = var.network
      ssl_mode        = "ENCRYPTED_ONLY"
    }
  }
}
resource "google_storage_bucket" "artifacts" {
  name                        = var.name
  location                    = var.region
  uniform_bucket_level_access = true
  public_access_prevention    = "enforced"
}
output "host" { value = google_sql_database_instance.state.private_ip_address }
