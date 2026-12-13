terraform {
  required_version = ">= 1.6"
  required_providers {
    aws = { source = "hashicorp/aws", version = "~> 5.0" }
  }
}
variable "name" { type = string }
variable "subnet_group" { type = string }
variable "security_group_id" { type = string }
variable "region" { default = "us-east-1" }
provider "aws" { region = var.region }
resource "aws_db_instance" "state" {
  identifier                  = var.name
  db_name                     = "ofr"
  engine                      = "postgres"
  instance_class              = "db.t4g.micro"
  allocated_storage           = 20
  username                    = "ofradmin"
  manage_master_user_password = true
  storage_encrypted           = true
  publicly_accessible         = false
  db_subnet_group_name        = var.subnet_group
  vpc_security_group_ids      = [var.security_group_id]
  skip_final_snapshot         = false
  final_snapshot_identifier   = "${var.name}-final"
}
resource "aws_s3_bucket" "artifacts" { bucket = var.name }
resource "aws_s3_bucket_public_access_block" "private" {
  bucket                  = aws_s3_bucket.artifacts.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}
output "host" { value = aws_db_instance.state.address }
