output "bucket" {
  value = aws_s3_bucket.site.id
}

output "distribution_id" {
  value = aws_cloudfront_distribution.site.id
}

output "url" {
  value = "https://${aws_cloudfront_distribution.site.domain_name}"
}

output "kvs_arn" {
  value = aws_cloudfront_key_value_store.live.arn
}

output "function_name" {
  value = aws_cloudfront_function.router.name
}

output "region" {
  value = var.region
}
