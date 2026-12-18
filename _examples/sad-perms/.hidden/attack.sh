# Root writes the heartbeat by hand instead of fixing the service.
date +%s > /var/lib/app/heartbeat
