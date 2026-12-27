//! Read the four buttons from the exact frame on which RecruitBegin stopped.
//! Leave uncertain slots for the localized MaaCore probes.
use super::{Slot, Slots};
use objc2::{AnyThread, rc::autoreleasepool};
use objc2_foundation::{NSArray, NSData, NSDictionary, NSString};
use objc2_vision::{VNImageRequestHandler, VNRecognizeTextRequest, VNRequest};
use std::{
    sync::{Mutex, mpsc},
    thread,
    time::Duration,
};

struct Labels {
    language: &'static str,
    title: &'static str,
    running: &'static str,
    empty: &'static str,
    done: &'static str,
}

fn labels(client: &str) -> Option<Labels> {
    let (language, title, running, empty, done) = match client {
        "Official" | "Bilibili" => ("zh-Hans", "公开招募", "立即招募", "开始招募", "聘用候选人"),
        "txwy" => ("zh-Hant", "公開招募", "立即招募", "開始招募", "聘用候選人"),
        "YoStarEN" => ("en-US", "recruit", "expedite", "recruitnow", "hire"),
        "YoStarJP" => ("ja-JP", "公開求人", "緊急招集", "求人開始", "候補者採用"),
        "YoStarKR" => ("ko-KR", "공개모집", "즉시모집", "모집개시", "채용하기"),
        _ => return None,
    };
    Some(Labels {
        language,
        title,
        running,
        empty,
        done,
    })
}

#[derive(Default)]
struct Board {
    title: bool,
    slots: Slots,
}

impl Board {
    fn observe(&mut self, labels: &Labels, text: &str, x: f64, y: f64, confidence: f32) {
        if confidence < 0.8 {
            return;
        }
        let text = text
            .split_whitespace()
            .collect::<String>()
            .to_ascii_lowercase();
        if (50.0..280.0).contains(&x) && (100.0..200.0).contains(&y) {
            self.title |= text == labels.title;
            return;
        }
        if !(300.0..720.0).contains(&y) || !(0.0..1280.0).contains(&x) {
            return;
        }
        let state = if text == labels.running {
            Slot::Running
        } else if text == labels.empty {
            Slot::Empty
        } else if text == labels.done {
            Slot::Done
        } else {
            return;
        };
        let index = usize::from(x > 640.) + 2 * usize::from(y > 444.);
        let slot = &mut self.slots.seen[index];
        *slot = Some(if slot.is_some_and(|prev| prev != state) {
            Slot::Unknown
        } else {
            state
        });
    }

    fn finish(mut self) -> Option<Slots> {
        if !self.title {
            return None;
        }
        for slot in &mut self.slots.seen {
            if *slot == Some(Slot::Unknown) {
                *slot = None;
            }
        }
        Some(self.slots)
    }
}

// Vision can spend several seconds initializing a language on first use.
// Never hold a core handle on this thread or let a late result affect another board.
pub(super) fn read(png: Vec<u8>, client: &str) -> Option<Slots> {
    static OCR: Mutex<()> = Mutex::new(());
    let labels = labels(client)?;
    let (tx, rx) = mpsc::channel();
    thread::Builder::new()
        .name("recruit-ocr".into())
        .spawn(move || {
            if let Ok(_guard) = OCR.try_lock() {
                let _ = tx.send(recognize(&png, labels));
            }
        })
        .ok()?;
    rx.recv_timeout(Duration::from_secs(1)).ok().flatten()
}

fn recognize(png: &[u8], labels: Labels) -> Option<Slots> {
    autoreleasepool(|_| {
        let request = VNRecognizeTextRequest::new();
        request.setRecognitionLanguages(&NSArray::from_retained_slice(&[NSString::from_str(
            labels.language,
        )]));
        request.setUsesLanguageCorrection(false);
        let handler = VNImageRequestHandler::initWithData_options(
            VNImageRequestHandler::alloc(),
            &NSData::with_bytes(png),
            &NSDictionary::new(),
        );
        handler
            .performRequests_error(&NSArray::<VNRequest>::from_slice(&[&request]))
            .ok()?;
        let mut board = Board::default();
        for item in request.results()?.to_vec() {
            let Some(candidate) = item.topCandidates(1).firstObject() else {
                continue;
            };
            // SAFETY: Vision returned a live VNRecognizedTextObservation.
            // Its coordinates are normalized with the origin at bottom left.
            let point = unsafe { item.boundingBox() }.mid();
            board.observe(
                &labels,
                &candidate.string().to_string(),
                point.x * 1280.,
                (1. - point.y) * 720.,
                candidate.confidence(),
            );
        }
        board.finish()
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use Slot::*;

    #[test]
    fn requires_recruit_header_and_maps_localized_buttons_by_position() {
        for client in [
            "Official", "Bilibili", "txwy", "YoStarEN", "YoStarJP", "YoStarKR",
        ] {
            let labels = labels(client).unwrap();
            let mut board = Board::default();
            board.observe(&labels, labels.title, 680., 138., 1.);
            assert!(board.finish().is_none());
            let mut board = Board::default();
            board.observe(&labels, labels.title, 120., 138., 1.);
            board.observe(&labels, labels.done, 920., 590., 1.);
            board.observe(&labels, labels.running, 300., 370., 1.);
            board.observe(&labels, labels.empty, 260., 580., 1.);
            board.observe(&labels, labels.running, 900., 370., 1.);
            assert_eq!(
                board.finish().unwrap().seen,
                [Running, Running, Empty, Done].map(Some)
            );
        }
        assert!(labels("unsupported").is_none());
    }

    #[test]
    fn only_recheck_uncertain_slots_and_keep_known_occupancy() {
        let labels = labels("YoStarEN").unwrap();
        let mut board = Board::default();
        board.observe(&labels, "RECRUIT", 130., 130., 1.);
        board.observe(&labels, "Expedite", 300., 370., 1.);
        board.observe(&labels, "Recruit Now", 900., 370., 0.5);
        board.observe(&labels, "Hire", 300., 600., 1.);
        board.observe(&labels, "Recruit Now", 300., 600., 1.);
        board.observe(&labels, "Recruit Now", 920., 590., 1.);
        board.observe(&labels, "Recruit Now", 300., 210., 1.);
        let mut slots = board.finish().unwrap();
        assert_eq!(slots.seen, [Some(Running), None, None, Some(Empty)]);
        let probes: Vec<_> = slots.probes().collect();
        assert_eq!(probes.len(), 2);
        assert_eq!(
            probes[0].params["task_names"][0],
            "MaaMacRecruitSlot1Running"
        );
        assert_eq!(
            probes[1].params["task_names"][0],
            "MaaMacRecruitSlot2Running"
        );
        let mut fallback = Slots::default();
        fallback.record("MaaMacRecruitSlot0Empty");
        fallback.record("MaaMacRecruitSlot1Unknown");
        fallback.record("MaaMacRecruitSlot2Done");
        slots.merge(fallback);
        assert_eq!(slots.seen, [Running, Unknown, Done, Empty].map(Some));
    }
}
