//! Normalized 1280 × 720 coordinates, relative to the supplied image.
use objc2::{AnyThread, rc::autoreleasepool};
use objc2_foundation::{NSArray, NSData, NSDictionary, NSString};
use objc2_vision::{VNImageRequestHandler, VNRecognizeTextRequest, VNRequest};

pub(super) fn recognize(
    png: &[u8],
    language: &str,
    mut observe: impl FnMut(&str, f64, f64, f32),
) -> Option<()> {
    autoreleasepool(|_| {
        let request = VNRecognizeTextRequest::new();
        request.setRecognitionLanguages(&NSArray::from_retained_slice(&[NSString::from_str(
            language,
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

        for item in request.results()?.to_vec() {
            let Some(candidate) = item.topCandidates(1).firstObject() else {
                continue;
            };
            // SAFETY: Vision returned a live VNRecognizedTextObservation.
            // Its coordinates are normalized with the origin at bottom left.
            let point = unsafe { item.boundingBox() }.mid();
            observe(
                &candidate.string().to_string(),
                point.x * 1280.,
                (1. - point.y) * 720.,
                candidate.confidence(),
            );
        }
        Some(())
    })
}
