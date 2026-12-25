package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

// Client minimal du protocole Epson ESC/I-2, transporté par des trames « IS »
// sur le port TCP 1865.

const (
	cmdData   = 0x2000
	cmdLock   = 0x2100
	cmdUnlock = 0x2101
	ack       = 0x06

	replySize = 64
	maxPacket = 64 << 20
	ioTimeout = 30 * time.Second
)

// Zone de la vitre en centièmes de pouce (A4).
const (
	areaW = 827
	areaH = 1169
)

type scanner struct {
	conn   net.Conn
	broken bool // échange interrompu : le scanner ne répondra plus proprement
}

var errBusy = errors.New("scanner occupé par un autre poste ou un scan interrompu, réessayez (5 min au maximum)")

type scanOptions struct {
	dpi     int
	gray    bool
	quality int
}

func dialScanner(host string) (*scanner, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, "1865"), 8*time.Second)
	if err != nil {
		return nil, fmt.Errorf("scanner injoignable (%s) : est-il allumé ? %w", host, err)
	}
	s := &scanner{conn: conn}
	if err := s.open(); err != nil {
		conn.Close()
		return nil, err
	}
	return s, nil
}

func (s *scanner) open() error {
	hello, err := s.recv()
	if err != nil {
		return err
	}
	if len(hello) > 5 { // l'accueil contient l'adresse du poste qui tient le verrou
		return errBusy
	}
	// Verrou exclusif, expiration 300 s (0x012c).
	if err := s.send(cmdLock, []byte{0x01, 0xa0, 0x04, 0x00, 0x00, 0x01, 0x2c}); err != nil {
		return err
	}
	if err := s.expectAck(errBusy.Error()); err != nil {
		return err
	}
	if err := s.sendData([]byte("\x1cX"), 1); err != nil { // passage en ESC/I-2
		return err
	}
	return s.expectAck("le scanner refuse le mode ESC/I-2")
}

func (s *scanner) Close() {
	// Toujours tenter de libérer le verrou, sans attendre si l'échange a échoué.
	if s.send(cmdUnlock, nil) == nil && !s.broken {
		s.recv()
	}
	s.conn.Close()
}

func (s *scanner) send(cmd uint16, payload []byte) error {
	b := []byte("IS")
	b = binary.BigEndian.AppendUint16(b, cmd)
	b = binary.BigEndian.AppendUint16(b, 12)
	b = binary.BigEndian.AppendUint32(b, uint32(len(payload)))
	b = append(b, 0, 0)
	b = append(b, payload...)
	s.conn.SetDeadline(time.Now().Add(ioTimeout))
	_, err := s.conn.Write(b)
	return err
}

// sendData envoie des octets au scanner en annonçant la taille de réponse attendue.
func (s *scanner) sendData(data []byte, reply int) error {
	b := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	b = binary.BigEndian.AppendUint32(b, uint32(reply))
	return s.send(cmdData, append(b, data...))
}

func (s *scanner) recv() (data []byte, err error) {
	defer func() { s.broken = s.broken || err != nil }()
	s.conn.SetDeadline(time.Now().Add(ioTimeout))
	var h [12]byte
	if _, err := io.ReadFull(s.conn, h[:]); err != nil {
		return nil, fmt.Errorf("lecture scanner : %w", err)
	}
	size := binary.BigEndian.Uint32(h[6:10])
	if h[0] != 'I' || h[1] != 'S' || size > maxPacket {
		return nil, errors.New("réponse invalide du scanner")
	}
	b := make([]byte, size)
	if _, err := io.ReadFull(s.conn, b); err != nil {
		return nil, fmt.Errorf("lecture scanner : %w", err)
	}
	return b, nil
}

func (s *scanner) expectAck(msg string) error {
	b, err := s.recv()
	if err != nil {
		return err
	}
	if len(b) != 1 || b[0] != ack {
		return errors.New(msg)
	}
	return nil
}

// command envoie une commande ESC/I-2 et renvoie les jetons de l'en-tête de
// réponse ainsi que les données qui suivent éventuellement.
func (s *scanner) command(name string, payload string) (tokens string, data []byte, err error) {
	header := fmt.Appendf(nil, "%-4sx%07X", name, len(payload))
	if payload == "" {
		err = s.sendData(header, replySize)
	} else if err = s.sendData(header, 0); err == nil {
		// L'en-tête est acquitté par une trame vide ; la réponse suit le bloc.
		if _, err = s.recv(); err == nil {
			err = s.sendData([]byte(payload), replySize)
		}
	}
	if err != nil {
		return
	}
	tokens, n, err := s.reply(name)
	if err != nil {
		return
	}
	if n > 0 {
		if err = s.sendData(nil, n); err != nil {
			return
		}
		if data, err = s.recv(); err == nil && len(data) != n {
			err = fmt.Errorf("%s : %d octets reçus au lieu de %d", name, len(data), n)
		}
	}
	return
}

func (s *scanner) reply(name string) (tokens string, size int, err error) {
	b, err := s.recv()
	if err != nil {
		return "", 0, err
	}
	if len(b) != replySize || b[4] != 'x' {
		return "", 0, fmt.Errorf("réponse invalide à %s : %q", name, b)
	}
	if got := string(b[:4]); got != fmt.Sprintf("%-4s", name) {
		return "", 0, fmt.Errorf("commande %s refusée (%s)", name, got)
	}
	n, err := strconv.ParseUint(string(b[5:12]), 16, 32)
	if err != nil {
		return "", 0, fmt.Errorf("réponse invalide à %s : %q", name, b)
	}
	tokens = string(b[12:])
	if i := strings.Index(tokens, "#err"); i >= 0 {
		return "", 0, fmt.Errorf("erreur du scanner : %s", strings.TrimRight(tokens[i+4:], "-# "))
	}
	return tokens, int(n), nil
}

// scan numérise la vitre et renvoie l'image JPEG produite par le scanner.
func (s *scanner) scan(o scanOptions, progress func(bytes int)) ([]byte, error) {
	color := "C024"
	if o.gray {
		color = "M008"
	}
	w := areaW * o.dpi / 100 &^ 7 // largeur multiple de 8
	h := areaH * o.dpi / 100
	params := fmt.Sprintf("#FB #COL%s#FMTJPG #JPGd%03d#RSMi%07d#RSSi%07d#BSZi%07d#ACQi%07di%07di%07di%07d",
		color, o.quality, o.dpi, o.dpi, 65536, 0, 0, w, h)

	tokens, _, err := s.command("PARA", params)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(tokens, "#parOK") {
		return nil, fmt.Errorf("paramètres refusés par le scanner : %s", tokens)
	}
	if _, _, err := s.command("TRDT", ""); err != nil {
		return nil, err
	}

	var img bytes.Buffer
	for {
		tokens, data, err := s.command("IMG", "")
		if err != nil {
			return nil, err
		}
		img.Write(data)
		progress(img.Len())
		if strings.Contains(tokens, "#atnCAN") {
			return nil, errors.New("numérisation annulée sur l'imprimante")
		}
		if strings.Contains(tokens, "#pen") { // fin de page
			break
		}
		if len(data) == 0 { // préchauffage ou tampon vide
			time.Sleep(100 * time.Millisecond)
		}
	}
	_, _, err = s.command("FIN", "")
	return img.Bytes(), err
}
