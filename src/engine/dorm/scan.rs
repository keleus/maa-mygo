//! Use the installed, localized InfrastPic templates on MaaCore's logical
//! 1280x720 frame. No screen capture of the user's Mac and no saved images.
use super::*;
use image::{RgbImage, imageops};
use std::io::Cursor;

type Point = (u32, u32);
type Area = (u32, u32, u32, u32);

pub(super) struct Templates {
    rooms: [RgbImage; 2],
    faces: [RgbImage; 3],
}

impl Templates {
    pub(super) fn load(rt: &Runtime, client: &str) -> Result<Self> {
        let read = |name: &str| -> Result<RgbImage> {
            let file = rt
                .layers()
                .into_iter()
                .rev()
                .flat_map(|p| [p.join("resource/global").join(client), p])
                .map(|p| {
                    p.join("resource/template/InfrastPic")
                        .join(name)
                        .with_extension("png")
                })
                .find(|p| p.is_file())
                .with_context(|| format!("缺少基建模板 {name}"))?;
            let img = image::open(file)?.into_rgb8();
            ensure!(
                (10..=150).contains(&img.width()) && (10..=70).contains(&img.height()),
                "宿舍模板尺寸不支持"
            );
            Ok(img)
        };
        Ok(Self {
            rooms: [read("Facilities/DormMini")?, read("Facilities/Dorm")?],
            faces: [
                read("Smiley/SmileyOnRest")?,
                read("Smiley/SmileyOnWork")?,
                read("Smiley/SmileyOnDistract")?,
            ],
        })
    }

    pub(super) fn rooms(&self, frame: &RgbImage) -> Result<Vec<Point>> {
        for (template, roi) in self
            .rooms
            .iter()
            .zip([(232, 213, 690, 434), (400, 220, 880, 500)])
        {
            let mut rooms = matches(frame, template, roi, 1, 22);
            if rooms.is_empty() {
                continue;
            }
            rooms.sort_by_key(|p| p.1);
            ensure!(
                rooms.len() <= 4 && rooms.windows(2).all(|w| w[1].1 - w[0].1 >= 55),
                "宿舍位置不明确"
            );
            return Ok(rooms
                .into_iter()
                .map(|(x, y, _)| (x + template.width() / 2, y + template.height() / 2))
                .collect());
        }
        anyhow::bail!("未识别到宿舍入口")
    }

    // The game pins the current room's selected cards even with the
    // unstationed filter. Ignore their blue selection strips.
    pub(super) fn page(&self, frame: &RgbImage) -> Result<Vec<Card>> {
        let mut cards = vec![];
        for (i, face) in self.faces.iter().enumerate() {
            for y in [280, 560] {
                for (x, y, score) in matches(frame, face, (400, y, 880, 80), 100, 24) {
                    if x < 408 || x + 117 > 1280 {
                        continue;
                    }
                    let blue = (y - 220..y - 60)
                        .flat_map(|row| (x - 18..x - 8).map(move |col| (col, row)))
                        .filter(|&(col, row)| {
                            let [r, g, b] = frame.get_pixel(col, row).0;
                            b > r.saturating_add(30) && g > r && b > g
                        })
                        .count();
                    if blue < 800 {
                        cards.push((score, x, y, i != 0));
                    }
                }
            }
        }
        // White outlines overlap across face templates. Use the closest
        // colour match for a card and reject ties between different moods.
        cards.sort_unstable();
        let mut unique: Vec<(u32, u32, u32, bool)> = vec![];
        for (score, x, y, tired) in cards {
            if let Some(&(prev, _, _, other)) = unique
                .iter()
                .find(|&&(_, a, b, _)| a.abs_diff(x) < 60 && b.abs_diff(y) < 60)
            {
                ensure!(other == tired || score > prev + 2, "心情标识不明确");
                continue;
            }
            unique.push((score, x, y, tired));
        }
        ensure!(
            !unique.is_empty() && unique.len() <= 12,
            "未识别到未进驻干员"
        );
        unique.sort_by_key(|&(_, x, y, _)| (x / 32, y));
        Ok(unique
            .into_iter()
            .map(|(_, x, y, tired)| {
                let portrait = imageops::crop_imm(frame, x + 6, y - 180, 90, 76).to_image();
                Card { tired, portrait }
            })
            .collect())
    }
}

pub(super) struct Card {
    pub tired: bool,
    portrait: RgbImage,
}

impl Card {
    fn same(&self, other: &Self) -> bool {
        let a = self.portrait.as_raw();
        let b = other.portrait.as_raw();
        a.iter()
            .zip(b)
            .map(|(&x, &y)| u32::from(x.abs_diff(y)))
            .sum::<u32>()
            < 14 * a.len() as u32
    }
}

// Each short swipe must leave a common sequence visible. This prevents a
// stuck scroll or a skipped page from producing a made-up waiting count.
pub(super) fn extend(cards: &mut Vec<Card>, page: Vec<Card>) -> Result<()> {
    let overlap = (0..=page.len().min(cards.len()))
        .rev()
        .find(|&n| {
            cards[cards.len() - n..]
                .iter()
                .zip(&page)
                .all(|(a, b)| a.same(b))
        })
        .unwrap_or_default();
    ensure!(
        cards.is_empty() || (overlap > 0 && overlap < page.len()),
        "未能确认未进驻列表翻页"
    );
    cards.extend(page.into_iter().skip(overlap));
    Ok(())
}

// Mean absolute colour error on the non-masked template. A small distributed
// sample rejects unrelated positions before the more expensive full check.
fn matches(
    frame: &RgbImage,
    icon: &RgbImage,
    (x, y, w, h): Area,
    mask: u8,
    limit: u32,
) -> Vec<(u32, u32, u32)> {
    let mut samples = Vec::new();
    for (u, v, p) in icon.enumerate_pixels() {
        if (p[0] as u16 + p[1] as u16 + p[2] as u16) / 3 >= mask as u16 {
            samples.push(((v * frame.width() + u) as usize * 3, p.0));
        }
    }
    if samples.len() < 24 || icon.width() > w || icon.height() > h {
        return vec![];
    }
    let data = frame.as_raw();
    let mut candidates = vec![];
    let step = samples.len() / 24;
    // Test bright details first so a uniform dark background cannot pass
    // just because most of a dorm label is dark grey.
    let mut bright = samples.clone();
    bright.sort_unstable_by_key(|&(_, p)| {
        std::cmp::Reverse(p.iter().map(|&v| u16::from(v)).sum::<u16>())
    });
    let anchors: Vec<_> = bright
        .iter()
        .take((bright.len() / 12).max(4))
        .step_by((bright.len() / 48).max(1))
        .take(4)
        .copied()
        .collect();

    for row in y..=y + h - icon.height() {
        for col in x..=x + w - icon.width() {
            let start = ((row * frame.width() + col) * 3) as usize;
            let error = |&(offset, [r, g, b]): &(usize, [u8; 3])| {
                let a = start + offset;
                u32::from(data[a].abs_diff(r))
                    + u32::from(data[a + 1].abs_diff(g))
                    + u32::from(data[a + 2].abs_diff(b))
            };
            if anchors.iter().map(error).sum::<u32>() > 4 * 3 * 60 {
                continue;
            }
            if samples
                .iter()
                .step_by(step)
                .take(24)
                .map(error)
                .sum::<u32>()
                > 24 * 3 * (limit + 5)
            {
                continue;
            }
            let score = samples.iter().map(error).sum::<u32>() / (samples.len() as u32 * 3);
            if score <= limit {
                candidates.push((score, col, row));
            }
        }
    }
    candidates.sort_unstable();
    let mut hits: Vec<(u32, u32, u32)> = vec![];
    for (score, x, y) in candidates {
        if hits
            .iter()
            .all(|&(u, v, _)| x.abs_diff(u) >= icon.width() || y.abs_diff(v) >= icon.height())
        {
            hits.push((x, y, score));
        }
    }
    hits
}

fn seconds(s: &str) -> Option<i64> {
    let normalized = s.replace('：', ":").replace(' ', "");
    let mut digits = normalized.split(':');
    let mut next = || {
        let part = digits.next()?;
        (part.len() == 2 && part.bytes().all(|b| b.is_ascii_digit()))
            .then(|| part.parse::<i64>().ok())?
    };
    let (h, m, s) = (next()?, next()?, next()?);
    (digits.next().is_none() && h < 24 && m < 60 && s < 60).then_some(3600 * h + 60 * m + s)
}

// Room details show three complete cards above the fold. After scrolling
// to the end, only read the final two. Both clocks and bars are in the
// right-hand detail pane. Never interpret an unreadable/empty bed as ready.
pub(super) fn beds(frame: &RgbImage, bottom: bool) -> Result<Vec<DateTime<Utc>>> {
    let now = Utc::now();
    let rows: &[(u32, u32)] = if bottom {
        &[(410, 457), (549, 596)]
    } else {
        &[(146, 192), (285, 332), (425, 472)]
    };
    let mut strip = RgbImage::new(120, rows.len() as u32 * 52);
    for (i, &(_, y)) in rows.iter().enumerate() {
        let clock = imageops::crop_imm(frame, 1085, y - 17, 120, 34).to_image();
        imageops::replace(&mut strip, &clock, 0, i as i64 * 52 + 9);
    }
    let mut png = Cursor::new(Vec::new());
    imageops::resize(
        &strip,
        480,
        strip.height() * 4,
        imageops::FilterType::Triangle,
    )
    .write_to(&mut png, image::ImageFormat::Png)?;
    let mut times = vec![None; rows.len()];
    super::super::vision::recognize(png.get_ref(), "en-US", |text, _, y, confidence| {
        let i = (y * rows.len() as f64 / 720.) as usize;
        if confidence >= 0.7
            && let Some(t) = seconds(text)
            && let Some(slot) = times.get_mut(i)
        {
            *slot = Some(t);
        }
    })
    .context("宿舍倒计时识别失败")?;
    rows.iter()
        .zip(times)
        .map(|(&(bar, _), time)| {
            let full = (bar - 1..=bar + 1).any(|y| {
                let lit = |row| {
                    (981..1186)
                        .filter(|&x| frame.get_pixel(x, row).0.iter().all(|&v| v > 200))
                        .count()
                };
                lit(y) >= 203 && lit(y - 8) < 180 && lit(y + 8) < 180
            });
            let seconds = time
                .or_else(|| full.then_some(0))
                .context("床位空缺或倒计时不完整")?;
            Ok(now + chrono::Duration::seconds(seconds))
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn scroll_requires_overlap_and_only_counts_new_cards() {
        let card = |n| Card {
            tired: true,
            portrait: RgbImage::from_pixel(4, 4, image::Rgb([n, n, n])),
        };
        let mut seen = vec![card(25), card(50), card(75)];
        extend(&mut seen, vec![card(50), card(75), card(110)]).unwrap();
        assert_eq!(seen.len(), 4);
        assert!(extend(&mut seen, vec![card(50), card(75), card(110)]).is_err());
        assert!(extend(&mut seen, vec![card(150), card(180)]).is_err());
    }

    #[test]
    fn only_complete_clocks_and_distinct_matches() {
        assert_eq!(seconds("02：10:03"), Some(7803));
        for s in ["", "02:10", "01:60:00", "25:18:10", "00:00:0O", "10:30:00x"] {
            assert_eq!(seconds(s), None);
        }
        let mut frame = RgbImage::new(128, 90);
        let icon = RgbImage::from_pixel(20, 20, image::Rgb([80, 210, 120]));
        imageops::replace(&mut frame, &icon, 20, 10);
        imageops::replace(&mut frame, &icon, 20, 50);
        assert_eq!(
            matches(&frame, &icon, (0, 0, 128, 90), 1, 12),
            vec![(20, 10, 0), (20, 50, 0)]
        );
    }
}

#[cfg(test)]
#[test]
#[ignore = "scripts/test-rest.py stages an isolated runtime and synthetic clocks"]
fn scan_isolated_fixture() {
    crate::model::validate_test_home().unwrap();
    let folder = std::path::PathBuf::from(std::env::var_os("MAA_MAC_HOME").unwrap());
    let read = |file: &str| image::open(folder.join(file)).unwrap().into_rgb8();
    let templates = Templates {
        rooms: [
            read("icons/Facilities/DormMini.png"),
            read("icons/Facilities/Dorm.png"),
        ],
        faces: [
            read("icons/Smiley/SmileyOnRest.png"),
            read("icons/Smiley/SmileyOnWork.png"),
            read("icons/Smiley/SmileyOnDistract.png"),
        ],
    };
    for (i, name) in ["top.png", "bottom.png"].iter().enumerate() {
        let now = Utc::now();
        let ts = beds(&read(name), i == 1).unwrap();
        assert_eq!(ts.len(), 3 - i);
        for (j, t) in ts.iter().enumerate() {
            assert_eq!((*t - now).num_seconds(), (j as i64 * 3600) + 1425);
        }
    }
    let mut im = RgbImage::from_pixel(1280, 720, image::Rgb([45, 45, 45]));
    for i in 0..4 {
        imageops::replace(&mut im, &templates.rooms[0], 600, 300 + 75 * i);
    }
    assert_eq!(templates.rooms(&im).unwrap().len(), 4);
    let mut im = RgbImage::from_pixel(1280, 720, image::Rgb([45, 45, 45]));
    for i in 0..10 {
        imageops::replace(
            &mut im,
            &templates.faces[if i < 2 { i as usize + 1 } else { 0 }],
            440 + 145 * (i / 2),
            305 + 280 * (i % 2),
        );
    }
    assert_eq!(
        templates
            .page(&im)
            .unwrap()
            .iter()
            .filter(|c| c.tired)
            .count(),
        2
    );
}
