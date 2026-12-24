sed -i 's/listen 8080/listen 80/; s#/var/www/sitee#/var/www/site#' /etc/nginx/sites-available/default
nginx -t && nginx -s reload
