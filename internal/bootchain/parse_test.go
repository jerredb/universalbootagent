package bootchain

import "testing"

const efi = `BootCurrent: 0007
BootOrder: 0005,0004,0002
Boot0002* Windows Boot Manager	HD(1,GPT,394e57af-bb36-4f7d-a05b-7cc299cfd511,0x800,0x2ee000)/\EFI\Microsoft\Boot\bootmgfw.efi5749
Boot0004* kali	HD(1,GPT,394e57af-bb36-4f7d-a05b-7cc299cfd511,0x800,0x2ee000)/\EFI\kali\grubx64.efi
Boot0005* KDE neon	HD(3,GPT,f69bd296-6844-4c50-94f5-9a833625edc7,0xcce4000,0x1dd000)/\EFI\neon\shimx64.efi
Boot0006* fwupd	HD(1,GPT,394e57af-bb36-4f7d-a05b-7cc299cfd511,0x800,0x2ee000)/\EFI\ubuntu\fwupdx64.efi
`

func TestParseEfibootmgr(t *testing.T) {
	i := ParseEfibootmgr(efi)
	o := i.Ordered()
	want := []string{"0005", "0004", "0002", "0006"}
	for n, id := range want {
		if o[n].ID != id {
			t.Fatalf("pos %d = %s, want %s", n, o[n].ID, id)
		}
	}
	if o[0].Loader != `\EFI\neon\shimx64.efi` || o[0].PartNum != 3 || o[0].PartGUID != "f69bd296-6844-4c50-94f5-9a833625edc7" {
		t.Fatalf("bad entry: %+v", o[0])
	}
	if o[2].Loader != `\EFI\Microsoft\Boot\bootmgfw.efi` {
		t.Fatalf("loader = %q", o[2].Loader)
	}
	if Classify(o[0].Loader) != "shim (-> grub)" || Classify(o[2].Loader) != "windows-bootmgr" {
		t.Fatal("classify")
	}
}

const grub = `set default="${saved_entry}"
menuentry 'Ubuntu' --class ubuntu {
  linux /vmlinuz
}
submenu 'Advanced options for Ubuntu' {
  menuentry 'Ubuntu, kernel 6.8' {
    linux /v
  }
  menuentry 'Ubuntu, recovery' {
    linux /v
  }
}
menuentry 'Windows Boot Manager (on /dev/sda1)' {
  chainloader /EFI/Microsoft/Boot/bootmgfw.efi
}
`

func TestParseGrubCfg(t *testing.T) {
	es := ParseGrubCfg(grub, "1>1")
	if len(es) != 3 || len(es[1].Sub) != 2 || es[2].Title[:7] != "Windows" {
		t.Fatalf("tree: %+v", es)
	}
	if !es[1].Default || !es[1].Sub[1].Default || es[1].Sub[0].Default || es[0].Default {
		t.Fatalf("default marking: %+v", es)
	}
}

func TestParseBcdedit(t *testing.T) {
	b := ParseBcdedit("Windows Boot Manager\r\n--------------------\r\nidentifier              {bootmgr}\r\ndefault                 {current}\r\ndisplayorder            {current}\r\n                        {abc}\r\n\r\nWindows Boot Loader\r\n-------------------\r\nidentifier              {current}\r\n")
	if len(b) != 2 || len(b[0].Fields["displayorder"]) != 2 || b[0].Fields["displayorder"][1] != "{abc}" {
		t.Fatalf("%+v", b)
	}
}
