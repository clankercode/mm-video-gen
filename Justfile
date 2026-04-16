build:
	make build

install:
	make install

update-service: install
	systemctl --user restart mm-video-gen
	echo "Service updated and restarted."
