output "shell" {
  description = "Open a shell on the server."
  value       = "aws ssm start-session --region ${var.region} --target ${aws_instance.server.id}"
}

output "kube_api_tunnel" {
  description = "Forward the Kubernetes API to 127.0.0.1:6443. The kubeconfig is /etc/rancher/k3s/k3s.yaml on the server."
  value       = "aws ssm start-session --region ${var.region} --target ${aws_instance.server.id} --document-name AWS-StartPortForwardingSession --parameters portNumber=6443,localPortNumber=6443"
}
