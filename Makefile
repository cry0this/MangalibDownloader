all:
	go build -o MangalibDownloader main.go

clean:
	rm -v MangalibDownloader
