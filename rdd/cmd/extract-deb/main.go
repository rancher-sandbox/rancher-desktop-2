// SPDX-License-Identifier: Apache-2.0
// SPDX-FileCopyrightText: SUSE LLC
// SPDX-FileCopyrightText: The Rancher Desktop Authors

// Command extract-deb unpacks named files from the data.tar.xz of a Debian
// package. The build runs it on Windows as well as on Unix, where host tools
// such as ar and xz cannot be assumed, so it reads the ar and xz formats in Go.
//
// Usage: extract-deb [--dest DIR] DEB MEMBER...
//
// Each MEMBER is a path inside the package, like usr/bin/dockerd. It lands at
// the same path under DIR (default "."), with the mode the package gives it.
// The command fails if a MEMBER is missing or is not a regular file.
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/ulikunitz/xz"
)

const (
	arMagic      = "!<arch>\n"
	arHeaderSize = 60
	dataMember   = "data.tar.xz"
)

func main() {
	dest := flag.String("dest", ".", "directory to extract into")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "Usage: %s [--dest DIR] DEB MEMBER...\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() < 2 {
		flag.Usage()
		os.Exit(2)
	}
	if err := extract(flag.Arg(0), *dest, flag.Args()[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "extract-deb: %v\n", err)
		os.Exit(1)
	}
}

// extract writes each named member of the deb's data archive under dest.
func extract(deb, dest string, members []string) error {
	want := make(map[string]bool, len(members))
	for _, member := range members {
		clean := path.Clean(member)
		if !filepath.IsLocal(clean) {
			return fmt.Errorf("member %q must be a relative path inside the package", member)
		}
		want[clean] = true
	}

	file, err := os.Open(deb)
	if err != nil {
		return err
	}
	defer file.Close()

	data, err := dataArchive(file)
	if err != nil {
		return fmt.Errorf("%s: %w", deb, err)
	}
	decoder, err := xz.NewReader(data)
	if err != nil {
		return fmt.Errorf("%s: %w", dataMember, err)
	}

	tr := tar.NewReader(decoder)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("failed to read %s: %w", dataMember, err)
		}
		name := path.Clean(header.Name)
		if !want[name] {
			continue
		}
		// want holds only the members the caller named, which were checked
		// above, so this guards against a path that escapes dest regardless.
		if !filepath.IsLocal(name) {
			return fmt.Errorf("%s escapes the destination", name)
		}
		if header.Typeflag != tar.TypeReg {
			return fmt.Errorf("%s is not a regular file", name)
		}
		if err := writeFile(filepath.Join(dest, filepath.FromSlash(name)), os.FileMode(header.Mode).Perm(), tr); err != nil {
			return err
		}
		delete(want, name)
	}

	if len(want) > 0 {
		missing := make([]string, 0, len(want))
		for _, member := range members {
			if want[path.Clean(member)] {
				missing = append(missing, member)
			}
		}
		return fmt.Errorf("%s has no %s", deb, strings.Join(missing, ", "))
	}
	return nil
}

// writeFile copies r to name, creating the parent directories. It replaces
// an existing file so that a rerun never writes through a link.
func writeFile(name string, mode os.FileMode, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, r); err != nil {
		out.Close()
		return fmt.Errorf("failed to write %s: %w", name, err)
	}
	return out.Close()
}

// dataArchive returns a reader over the data.tar.xz member of an ar archive. A
// deb whose data archive uses another compression has a member by another name
// and is refused rather than guessed at.
func dataArchive(r io.Reader) (io.Reader, error) {
	br := bufio.NewReader(r)
	magic := make([]byte, len(arMagic))
	if _, err := io.ReadFull(br, magic); err != nil || string(magic) != arMagic {
		return nil, errors.New("not an ar archive")
	}

	var names []string
	for {
		header := make([]byte, arHeaderSize)
		if _, err := io.ReadFull(br, header); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("failed to read an ar header: %w", err)
		}
		if !bytes.HasSuffix(header, []byte("`\n")) {
			return nil, errors.New("corrupt ar header")
		}
		name := strings.TrimRight(strings.TrimSpace(string(header[:16])), "/")
		size, err := strconv.ParseInt(strings.TrimSpace(string(header[48:58])), 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("bad size for ar member %q", name)
		}
		if name == dataMember {
			return io.LimitReader(br, size), nil
		}
		names = append(names, name)
		// Members are padded to an even length.
		if _, err := io.CopyN(io.Discard, br, size+size%2); err != nil {
			return nil, fmt.Errorf("failed to skip ar member %q: %w", name, err)
		}
	}
	return nil, fmt.Errorf("no %s member (found %s)", dataMember, strings.Join(names, ", "))
}
