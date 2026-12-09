"""Package the 1024 px Amber masters with ImageMagick and Apple's iconutil."""
import argparse
import json
import os
from pathlib import Path
from subprocess import run
from tempfile import TemporaryDirectory

ROOT=Path(__file__).resolve().parent
os.chdir(ROOT)
cli=argparse.ArgumentParser(description=__doc__)
cli.add_argument('--renders',default='renders',help='folder holding tile, foreground, dark and tinted .png')
cli.add_argument('--set',default='AppIcon',help='asset catalog set name; an alternate icon needs its own')
cli.add_argument('--out',default='exports',help='folder for the platform packages and their contact sheet')
opts=cli.parse_args()
# An alternate set's Android resources take a suffix, so both sets can share one res/ tree.
sfx=opts.set.removeprefix('AppIcon').strip('-_').lower()
sfx='_'+sfx if sfx else ''
R=Path(opts.renders)
OUT=Path(opts.out)
tile,fg,dark,gray=[R/(s+'.png') for s in ('tile','foreground','dark','tinted')]
def mag(*args):
    run(['magick',*map(str,args)],check=True)
def folder(name):
    p=OUT/name
    p.mkdir(parents=True,exist_ok=True)
    return p
def png(src,size,dst):
    mag(src,'-filter','Lanczos','-resize',f'{size}x{size}','-strip',dst)
def contents(path,**fields):
    manifest={'info':{'version':1,'author':'xcode'},**fields}
    (path/'Contents.json').write_text(json.dumps(manifest,indent=2)+'\n')
def catalog(platform,items):
    path=folder(f'{platform}/{opts.set}.appiconset')
    images=[]
    for src,name,size,attrs in items:
        png(src,size,path/name)
        images.append(dict(filename=name,**attrs))
    contents(path,images=images)
def appearance(value):
    return {'appearances':[{'appearance':'luminosity','value':value}]}
def ico(src,dst,sizes):
    mag(src,'-define','icon:auto-resize='+','.join(map(str,sizes)),dst)
def sheet(groups):
    # Native thumbnails sit beneath labeled previews; large assets share a scale.
    cols=6
    height=sum(44+110*((len(items)+cols-1)//cols) for _,items in groups)
    args=['-size',f'840x{height}','xc:#231e20','-font','/System/Library/Fonts/Supplemental/Arial.ttf','-fill','#f1e9db']
    y=0
    for title,items in groups:
        args+=['-pointsize','18','-annotate',f'+16+{y+28}',title]
        y+=44
        for i,(src,label,size) in enumerate(items):
            x=140*(i%cols)
            row=y+110*(i//cols)
            args+=['(',str(src)+'[0]','-resize',f'{size}x{size}',')','-geometry',f'+{x+(140-size)//2}+{row+(76-size)//2}','-composite','-pointsize','12','-annotate',f'+{x+15}+{row+98}',label]
        y+=110*((len(items)+cols-1)//cols)
    mag(*args,'contact-sheet.png' if opts.out=='exports' else OUT/'contact-sheet.png')

with TemporaryDirectory(dir=ROOT) as tmp:
    tmp=Path(tmp)
    mac=tmp/'mac.png'
    mask=tmp/'mask.png'
    # The block is already the icon shape: put it on Apple's 824 grid and drop
    # the system-style shadow from its own alpha.
    mag(fg,'-resize','824x824','-background','none','-gravity','center','-extent','1024x1024',tmp/'body.png')
    mag(tmp/'body.png','-alpha','extract','-background','white','-alpha','shape',mask)
    mag(mask,'-background','black','-shadow','40x14+0+12','+repage','-background','none','-gravity','center','-extent','1024x1024',tmp/'shadow.png')
    mag('-size','1024x1024','xc:none','-colorspace','sRGB',tmp/'shadow.png','-composite',tmp/'body.png','-composite','PNG32:'+str(mac))
    icons=tmp/'Amber.iconset'
    icons.mkdir()
    items=[]
    for n in [16,32,128,256,512]:
        for scale in [1,2]:
            name=f'icon_{n}x{n}'+('@2x' if scale==2 else '')+'.png'
            png(mac,n*scale,icons/name)
            items.append((mac,name,n*scale,dict(idiom='mac',size=f'{n}x{n}',scale=f'{scale}x')))
    catalog('macOS',items)
    import struct
    chunks=[]
    for code,item in zip(['icp4','ic11','icp5','ic12','ic07','ic13','ic08','ic14','ic09','ic10'],items,strict=True):
        data=(icons/item[1]).read_bytes()
        chunks.append(code.encode()+struct.pack('>I',len(data)+8)+data)
    data=b''.join(chunks)
    (OUT/'macOS/Amber.icns').write_bytes(b'icns'+struct.pack('>I',len(data)+8)+data)
    back=folder('IconComposer')/'background.png'
    mag('-size','1024x1024','radial-gradient:#422a22-#100d10',back)
    png(fg,1024,back.parent/'foreground.png')
    opaque=tmp/'tinted.png'
    mag(gray,'-background','#141414','-alpha','remove','-alpha','off',opaque)
    catalog('iOS',[(src,name+'.png',1024,dict(idiom='universal',platform='ios',size='1024x1024',**extra)) for src,name,extra in [(tile,'Amber',{}),(dark,'Amber-dark',appearance('dark')),(opaque,'Amber-tinted',appearance('tinted'))]])
    catalog('watchOS',[(tile,'Amber.png',1024,dict(idiom='universal',platform='watchos',size='1024x1024'))])
    stack=folder(f'visionOS/{opts.set}.solidimagestack')
    layers=[]
    for name,src in [('Front',fg),('Back',back)]:
        layer=stack/(name+'.solidimagestacklayer')
        path=layer/'Content.imageset'
        path.mkdir(parents=True,exist_ok=True)
        contents(layer,content={'filename':'Content.imageset'})
        png(src,1024,path/'Amber.png')
        contents(path,images=[dict(idiom='vision',filename='Amber.png',scale='2x')])
        layers.append(dict(filename=layer.name))
    contents(stack,layers=layers)
    mono=tmp/'mono.png'
    # Android colors the alpha mask. A chevron-shaped opening preserves the mark.
    mag(gray,'-colorspace','gray','-level','10%,52%','(',gray,'-alpha','extract',')','-compose','Multiply','-composite','-alpha','copy','-channel','RGB','-evaluate','set','100%','+channel',mono)
    android=folder('Android')
    densities=[]
    for density,n in [('ldpi',81),('mdpi',108),('hdpi',162),('xhdpi',216),('xxhdpi',324),('xxxhdpi',432)]:
        path=folder('Android/res/drawable-'+density)
        # The amber is the whole tile: it is the background layer, full bleed, and
        # the launcher's mask cuts it. The foreground layer stays empty.
        mag('-size',f'{n}x{n}','xc:none',path/f'foreground{sfx}.png')
        mag(mono,'-resize',f'{round(n*.81)}x{round(n*.81)}','-background','none','-gravity','center','-extent',f'{n}x{n}',path/f'monochrome{sfx}.png')
        png(tile,n,path/f'background{sfx}.png')
        densities.append((path/f'background{sfx}.png',f'{density} · {n}',72))
    xml=folder('Android/res/mipmap-anydpi-v26')
    (xml/f'ic_launcher{sfx}.xml').write_text(f'<adaptive-icon xmlns:android="http://schemas.android.com/apk/res/android">\n    <background android:drawable="@drawable/background{sfx}"/>\n    <foreground android:drawable="@drawable/foreground{sfx}"/>\n    <monochrome android:drawable="@drawable/monochrome{sfx}"/>\n</adaptive-icon>\n')
    png(tile,512,android/'play-store.png')
    ico(fg,folder('Windows')/'Amber.ico',[256,128,64,48,32,24,16])
    web=folder('Web')
    ico(fg,web/'favicon.ico',[48,32,16])
    webitems=[]
    for name,n in [('favicon-16',16),('favicon-32',32),('apple-touch-icon',180),('pwa-192',192),('pwa-512',512),('maskable-512',512)]:
        path=web/(name+'.png')
        if name.startswith('maskable') or name=='apple-touch-icon': png(tile,n,path)
        else: png(fg,n,path)
        webitems.append((path,name,min(n,72)))
    (web/'site.webmanifest').write_text(json.dumps({'name':'Amber','icons':[dict(src=name+'.png',sizes=f'{n}x{n}',type='image/png',purpose=purpose) for name,n,purpose in [('pwa-192',192,'any'),('pwa-512',512,'any'),('maskable-512',512,'maskable')]]},indent=2)+'\n')
    sheet([('Amber  /  masters',[(s,label,72) for s,label in [(tile,'Default'),(dark,'Dark'),(fg,'Foreground'),(gray,'Tinted')]]),('Native pixel check',[(tile,f'{n} px',n) for n in (16,32,64)]),('macOS',[(icons/name,name[5:-4],min(n,72)) for _,name,n,_ in items]),('iOS, watchOS and visionOS',[(s,label,72) for s,label in [(tile,'iOS · 1024'),(opaque,'Tinted · 1024'),(dark,'Dark · 1024'),(tile,'Watch · 1024'),(back,'Vision · back'),(fg,'Vision · front')]]),('Android adaptive layers',densities+[(mono,'Monochrome',72),(back,'Background',72),(android/'play-store.png','Play · 512',72)]),('Windows ICO',[(tile,f'{n} px',min(72,n)) for n in (16,24,32,48,64,128,256)]),('Web',webitems)])
