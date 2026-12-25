// scan : numérise des documents depuis l'Epson ET-2710 du réseau vers un PDF.
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "Erreur :", err)
		os.Exit(1)
	}
}

func run() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	host := flag.String("host", "EPSON7FE761.local", "nom ou adresse IP de l'imprimante")
	dir := flag.String("dir", filepath.Join(home, "Documents", "Scans"), "dossier de sortie")
	dpi := flag.Int("dpi", 300, "résolution : 75, 150, 300, 600 ou 1200")
	gray := flag.Bool("gris", false, "niveaux de gris (fichier plus léger)")
	quality := flag.Int("q", 85, "qualité JPEG, de 1 à 100")
	single := flag.Bool("1", false, "une seule page, sans poser de question")
	noOpen := flag.Bool("no-open", false, "ne pas ouvrir le PDF à la fin")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage : scan [options] [nom du document]")
		flag.PrintDefaults()
	}
	flag.Parse()

	if !slices.Contains([]int{75, 150, 300, 600, 1200}, *dpi) {
		return fmt.Errorf("résolution %d non prise en charge (75, 150, 300, 600, 1200)", *dpi)
	}
	if *quality < 1 || *quality > 100 {
		return errors.New("la qualité doit être comprise entre 1 et 100")
	}
	for _, a := range flag.Args() {
		if strings.HasPrefix(a, "-") {
			return fmt.Errorf("placez l'option %s avant le nom du document", a)
		}
	}

	name := strings.TrimSuffix(strings.Join(flag.Args(), " "), ".pdf")
	if name == "" {
		name = time.Now().Format("scan_2006-01-02_15h04m05")
	}
	if strings.ContainsRune(name, '/') {
		return errors.New("le nom ne doit pas contenir de « / » (utilisez -dir pour le dossier)")
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}
	path, err := freePath(*dir, name)
	if err != nil {
		return err
	}

	opts := scanOptions{dpi: *dpi, gray: *gray, quality: *quality}
	stdin := bufio.NewReader(os.Stdin)
	var pages []page
	for {
		p, err := scanPage(*host, opts, len(pages)+1)
		if err != nil {
			if *single {
				return err
			}
			fmt.Fprintln(os.Stderr, "Erreur :", err)
		} else {
			pages = append(pages, p)
			// Enregistré après chaque page : une interruption ne perd rien.
			if err := save(path, buildPDF(pages)); err != nil {
				return err
			}
		}
		if *single {
			break
		}
		if err != nil {
			fmt.Print("[Entrée] réessayer   [q] terminer : ")
		} else {
			fmt.Print("[Entrée] page suivante   [q] terminer : ")
		}
		line, readErr := stdin.ReadString('\n')
		if readErr != nil || strings.TrimSpace(line) != "" {
			break
		}
	}
	if len(pages) == 0 {
		return errors.New("aucune page numérisée")
	}
	fmt.Printf("PDF enregistré (%d page(s)) : %s\n", len(pages), path)
	if !*noOpen {
		return exec.Command("open", path).Run()
	}
	return nil
}

func scanPage(host string, o scanOptions, num int) (page, error) {
	fmt.Printf("Page %d : connexion…", num)
	defer fmt.Println()
	s, err := dialScanner(host)
	if err != nil {
		return page{}, err
	}
	defer s.Close()
	data, err := s.scan(o, func(n int) {
		fmt.Printf("\rPage %d : numérisation… %d Ko ", num, n/1024)
	})
	if err != nil {
		return page{}, err
	}
	return newPage(data, o.dpi)
}

// freePath renvoie un chemin inexistant, pour ne jamais écraser un document.
func freePath(dir, name string) (string, error) {
	for i := 1; ; i++ {
		p := filepath.Join(dir, name+".pdf")
		if i > 1 {
			p = filepath.Join(dir, fmt.Sprintf("%s (%d).pdf", name, i))
		}
		_, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return p, nil
		}
		if err != nil {
			return "", err
		}
	}
}

func save(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
