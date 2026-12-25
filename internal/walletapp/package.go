package walletapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"eondeed/internal/codec"
	"eondeed/internal/material"
)

// 本文件管本机的资料包文件。
//
// 盐只存在于资料包里。一张已上链仓单的资料包丢了，就再也无法证明资料与链上的承诺相符，
// 所以这里的规则是：已有的文件从不覆盖，签发失败时只删自己这一次新建的那个。
//
// 文件以资产 ID 命名，而资产 ID 由发行人和 Nonce 决定。上一次签发断了线、节点还没同步到它时，
// 再签发一次会算出同一个资产 ID，于是同一个 ID 可能有几份资料包：第一份用默认名字，
// 其余的名字里带上承诺的前 16 位。哪一份是真的，以链上的承诺为准。

// PackagePath 返回一张仓单的资料包在本机的默认位置。
func (s *Service) PackagePath(id codec.Hash) string {
	return filepath.Join(s.home, "packages", id.String()+".json")
}

// savePackage 把新签发的资料包存成一个新文件，返回位置。
func (s *Service) savePackage(pkg *material.Package) (string, error) {
	path := s.PackagePath(pkg.AssetID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	err := writeNewJSON(path, pkg, 0o600)
	if errors.Is(err, os.ErrExist) {
		path = filepath.Join(filepath.Dir(path), fmt.Sprintf("%s.%s.json", pkg.AssetID, pkg.Commitment.String()[:16]))
		err = writeNewJSON(path, pkg, 0o600)
	}
	if err != nil {
		return "", err
	}
	return path, nil
}

// packagePaths 列出本机上这个资产 ID 的全部资料包，默认位置的排在最前。
func (s *Service) packagePaths(id codec.Hash) []string {
	var out []string
	path := s.PackagePath(id)
	if _, err := os.Stat(path); err == nil {
		out = append(out, path)
	}
	// 资产 ID 是十六进制，不含通配符；钱包目录的名字可能含，所以不用 Glob。
	entries, _ := os.ReadDir(filepath.Dir(path))
	var more []string
	for _, e := range entries {
		if ok, _ := filepath.Match(id.String()+".*.json", e.Name()); ok && !e.IsDir() {
			more = append(more, filepath.Join(filepath.Dir(path), e.Name()))
		}
	}
	sort.Strings(more)
	return append(out, more...)
}

// packageOf 找出与链上承诺相符的那份资料包，只读它的开头。没有时返回空。
func (s *Service) packageOf(id, commitment codec.Hash) (string, *material.Header) {
	for _, path := range s.packagePaths(id) {
		if pkg, err := material.LoadHeader(path); err == nil && pkg.AssetID == id && pkg.Commitment == commitment {
			return path, pkg
		}
	}
	return "", nil
}
