"""Generate the MiBeeBell app icon (bell + bee identity, orange brand color).

Renders a 1024px master with Pillow and downsamples to the fnOS package
sizes (64/256). Design (2026-10-31 v2, "cream & orange"): light warm-cream
rounded square that matches the fnOS desktop's light icon family (v1's
deep-space black read as a scary dark tile), MiBee orange (#F97316) bell
body with a lighter dome highlight, two dark amber bee stripes across the
skirt, deep-cyan (#0891B2) clapper dot (family accent + notification-dot
semantics; deepened from electric cyan so it stays readable on cream).
Deliberately distinct from the NVR bee logo (cyan primary).
"""

from PIL import Image, ImageDraw, ImageFilter

S = 1024
ORANGE = (234, 88, 12, 255)        # #EA580C — MiBee orange, deepened for light bg
ORANGE_HI = (251, 146, 60, 255)    # lighter dome (#FB923C)
HEM = (194, 65, 12, 255)           # #C2410C — hem band, darker for layer separation
STRIPE = (124, 45, 18, 255)        # dark amber bee stripes
CYAN = (8, 145, 178, 255)          # #0891B2 — clapper / family accent (light-bg readable)
BG_TOP = (255, 252, 247, 255)      # warm white
BG_BOT = (255, 237, 213, 255)      # light cream (orange-100)


def vertical_gradient(size, top, bottom):
    img = Image.new("RGBA", (size, size))
    px = img.load()
    for y in range(size):
        t = y / (size - 1)
        r = int(top[0] + (bottom[0] - top[0]) * t)
        g = int(top[1] + (bottom[1] - top[1]) * t)
        b = int(top[2] + (bottom[2] - top[2]) * t)
        for x in range(size):
            px[x, y] = (r, g, b, 255)
    return img


def rounded_mask(size, radius):
    m = Image.new("L", (size, size), 0)
    ImageDraw.Draw(m).rounded_rectangle([0, 0, size - 1, size - 1], radius=radius, fill=255)
    return m


img = vertical_gradient(S, BG_TOP, BG_BOT)

# Soft orange glow behind the bell (drawn on a blur layer).
glow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
ImageDraw.Draw(glow).ellipse([S * 0.22, S * 0.16, S * 0.78, S * 0.84], fill=(249, 115, 22, 70))
img = Image.alpha_composite(img, glow.filter(ImageFilter.GaussianBlur(S * 0.09)))

# Grounding shadow under the bell: keeps the cream tile from floating on
# light wallpapers and gives the bell depth.
shadow = Image.new("RGBA", (S, S), (0, 0, 0, 0))
ImageDraw.Draw(shadow).ellipse([S * 0.22, S * 0.745, S * 0.78, S * 0.795], fill=(120, 53, 15, 110))
img = Image.alpha_composite(img, shadow.filter(ImageFilter.GaussianBlur(S * 0.025)))

d = ImageDraw.Draw(img)

cx = S * 0.5

# Bell handle (top knob + short stem).
d.rounded_rectangle([cx - S * 0.045, S * 0.115, cx + S * 0.045, S * 0.185], radius=S * 0.04, fill=ORANGE_HI)
d.rounded_rectangle([cx - S * 0.022, S * 0.17, cx + S * 0.022, S * 0.235], radius=S * 0.02, fill=ORANGE)

# Bell dome: upper half-ellipse, lighter violet for a highlight feel.
d.pieslice([S * 0.29, S * 0.17, S * 0.71, S * 0.72], start=180, end=360, fill=ORANGE_HI)

# Bell skirt: flare from the dome base down-and-out (left/right edges bow out).
skirt = [
    (S * 0.29, S * 0.44),                       # dome left
    (S * 0.71, S * 0.44),                       # dome right
    (S * 0.785, S * 0.66),                      # right flare
    (S * 0.795, S * 0.705),                     # right hem
    (S * 0.205, S * 0.705),                     # left hem
    (S * 0.215, S * 0.66),                      # left flare
]
d.polygon(skirt, fill=ORANGE)

# Re-draw dome over the skirt seam so the silhouette is continuous.
d.pieslice([S * 0.29, S * 0.17, S * 0.71, S * 0.72], start=180, end=360, fill=ORANGE_HI)
# A soft seam blend: narrow lighter band where dome meets skirt.
d.rectangle([S * 0.29, S * 0.435, S * 0.71, S * 0.475], fill=ORANGE_HI)

# Bee stripes: two dark diagonal bands across the skirt (the "bee" identity).
stripe = Image.new("RGBA", (S, S), (0, 0, 0, 0))
sd = ImageDraw.Draw(stripe)
sd.polygon([(S * 0.24, S * 0.56), (S * 0.80, S * 0.50), (S * 0.80, S * 0.555), (S * 0.24, S * 0.615)], fill=STRIPE)
sd.polygon([(S * 0.235, S * 0.635), (S * 0.79, S * 0.585), (S * 0.79, S * 0.64), (S * 0.235, S * 0.69)], fill=STRIPE)
# Clip stripes to the bell silhouette (dome circle + skirt box region).
bell_mask = Image.new("L", (S, S), 0)
md = ImageDraw.Draw(bell_mask)
md.pieslice([S * 0.29, S * 0.17, S * 0.71, S * 0.72], start=180, end=360, fill=255)
md.polygon(skirt, fill=255)
img.paste(stripe, (0, 0), Image.composite(stripe.split()[3], Image.new("L", (S, S), 0), bell_mask))

d = ImageDraw.Draw(img)

# Hem: bright rim line under the skirt.
d.rounded_rectangle([S * 0.195, S * 0.70, S * 0.805, S * 0.735], radius=S * 0.018, fill=HEM)

# Clapper: electric-cyan dot (notification-dot semantics + family accent),
# with a tiny cyan glow.
clap = Image.new("RGBA", (S, S), (0, 0, 0, 0))
ImageDraw.Draw(clap).ellipse([cx - S * 0.075, S * 0.775, cx + S * 0.075, S * 0.925], fill=CYAN)
img = Image.alpha_composite(img, clap.filter(ImageFilter.GaussianBlur(S * 0.012)))
img = Image.alpha_composite(img, clap)

# Round the corners to the app-square mask.
mask = rounded_mask(S, int(S * 0.225))
out = Image.new("RGBA", (S, S), (0, 0, 0, 0))
out.paste(img, (0, 0), mask)

import os
# Output into the packaging template (deploy/fnos/): root copies plus
# app/ui/images copies. They live in separate directories on purpose —
# on case-insensitive filesystems ICON.PNG / icon_64.png in ONE directory
# would collide by name.
dst = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
os.makedirs(os.path.join(dst, "app", "ui", "images"), exist_ok=True)
for size, name in [(256, "ICON_256.PNG"), (64, "ICON.PNG")]:
    out.resize((size, size), Image.LANCZOS).save(os.path.join(dst, name))
for size, name in [(256, "bello_256.png"), (64, "bello_64.png")]:
    out.resize((size, size), Image.LANCZOS).save(
        os.path.join(dst, "app", "ui", "images", name))
print("icons written under", os.path.abspath(dst))
