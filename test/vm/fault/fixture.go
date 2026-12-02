package main

// DMSTEST fixtures. Starts an HTTP server on the supplied test VM address.

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"path/filepath"
)

func main() {
	dir := flag.String("dir", ".", "fixture directory")
	addr := flag.String("addr", "127.0.0.1:8765", "listen address")
	flag.Parse()
	if err := os.MkdirAll(*dir, 0755); err != nil {
		log.Fatal(err)
	}
	data := make([]byte, 256<<10)
	for i := range data {
		data[i] = byte(i % 251)
	}
	if err := os.WriteFile(filepath.Join(*dir, "fixture.bin"), data, 0644); err != nil {
		log.Fatal(err)
	}
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(*dir, "fixture.sha256"), []byte(hash), 0644); err != nil {
		log.Fatal(err)
	}

	file, err := os.Create(filepath.Join(*dir, "fixture.zip"))
	if err != nil {
		log.Fatal(err)
	}
	z := zip.NewWriter(file)
	manifest := make(map[string]string)
	for i := range 24 {
		name := "entry-" + string(rune('a'+i)) + ".bin"
		w, err := z.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			log.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			log.Fatal(err)
		}
		manifest[name] = hash
	}
	if err := z.Close(); err != nil {
		log.Fatal(err)
	}
	if err := file.Close(); err != nil {
		log.Fatal(err)
	}
	b, err := json.Marshal(manifest)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(*dir, "zip.json"), b, 0644); err != nil {
		log.Fatal(err)
	}
	log.Fatal(http.ListenAndServe(*addr, http.FileServer(http.Dir(*dir))))
}
