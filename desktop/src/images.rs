use super::*;
use base64::prelude::*;
use std::io::Cursor;

const LIMIT: usize = 8 << 20;
const INVALID: &str =
    "Paste a PNG, JPEG, WebP, GIF or BMP up to 8192 pixels per side and 16 megapixels.";

#[derive(Default)]
pub struct Draft {
    pub text: String,
    pub images: Vec<Arc<Image>>,
}

pub struct Preview {
    pub id: String,
    pub image: Arc<Image>,
    pub loading: bool,
}

fn prepare(bytes: &[u8]) -> Result<Arc<Image>, &'static str> {
    use image::ImageFormat as Format;
    if bytes.len() > LIMIT {
        return Err("Image exceeds 8 MiB.");
    }
    let format = image::guess_format(bytes).map_err(|_| INVALID)?;
    if !matches!(
        format,
        Format::Png | Format::Jpeg | Format::WebP | Format::Gif | Format::Bmp
    ) {
        return Err(INVALID);
    }
    let reader = image::ImageReader::with_format(Cursor::new(bytes), format);
    let (w, h) = reader.into_dimensions().map_err(|_| INVALID)?;
    if w == 0 || h == 0 || w > 8192 || h > 8192 || w * h > 4096 * 4096 {
        return Err(INVALID);
    }
    let (kind, data) = match format {
        Format::Png => (ImageFormat::Png, bytes.to_vec()),
        Format::Jpeg => (ImageFormat::Jpeg, bytes.to_vec()),
        _ => {
            let img = image::load_from_memory_with_format(bytes, format).map_err(|_| INVALID)?;
            let mut png = Cursor::new(Vec::new());
            img.write_to(&mut png, Format::Png).map_err(|_| INVALID)?;
            (ImageFormat::Png, png.into_inner())
        }
    };
    Ok(Arc::new(Image::from_bytes(kind, data)))
}

impl Session {
    pub fn paste_images(&mut self, item: &ClipboardItem) -> bool {
        let mut next = self.attachments.clone();
        for entry in item.entries() {
            let ClipboardEntry::Image(image) = entry else {
                continue;
            };
            if !self.supports_images {
                self.error = "Update and restart the receiver to paste images.".into();
                return true;
            }
            if next.len() >= 4 {
                self.error = "Attach up to 4 images per message.".into();
                return true;
            }
            match prepare(&image.bytes) {
                Ok(img) => next.push(img),
                Err(reason) => {
                    self.error = reason.into();
                    return true;
                }
            }
        }
        if next.len() == self.attachments.len() {
            return false;
        }
        if next.iter().map(|img| img.bytes.len()).sum::<usize>() > LIMIT {
            self.error = "Images must total 8 MiB or less.".into();
            return true;
        }
        self.error.clear();
        self.attachments = next;
        true
    }

    pub fn receive_image(&mut self, v: &Value) {
        if v["chat"] != self.chat.id {
            return;
        }
        let id = string(&v["id"]);
        let full = v["full"] == true;
        if full
            && !self
                .preview
                .as_ref()
                .is_some_and(|p| p.id == id && p.loading)
        {
            return;
        }
        let image = v["data"]
            .as_str()
            .and_then(|s| BASE64_STANDARD.decode(s).ok())
            .and_then(|b| prepare(&b).ok());
        match (image, full) {
            (Some(image), true) => {
                self.preview = Some(Preview {
                    id,
                    image,
                    loading: false,
                })
            }
            (Some(image), false) => {
                self.thumbnails.insert(id, image);
            }
            (None, _) => {
                if full {
                    self.preview = None
                }
                self.error = "Image unavailable on the receiver.".into();
            }
        }
    }
}

pub fn encode(images: &[Arc<Image>]) -> Vec<String> {
    images
        .iter()
        .map(|i| BASE64_STANDARD.encode(&i.bytes))
        .collect()
}

#[cfg(test)]
mod tests {
    use super::{Arc, ClipboardItem, Image, LIMIT, Preview, Session, encode, json, prepare};

    fn sample() -> Arc<Image> {
        prepare(include_bytes!("../../cmd/nyanex/rofi-cat.png")).unwrap()
    }

    #[test]
    fn paste_falls_through_for_text_and_limits_images() {
        let mut s = Session::default();
        assert!(!s.paste_images(&ClipboardItem::new_string("text".into())));
        let item = ClipboardItem::new_image(&sample());
        assert!(s.paste_images(&item));
        assert!(s.attachments.is_empty());
        s.supports_images = true;
        for _ in 0..5 {
            assert!(s.paste_images(&item));
        }
        assert_eq!(s.attachments.len(), 4);
        assert!(s.error.contains("4 images"));
        assert!(prepare(b"<svg/>").is_err());
        assert!(prepare(&vec![0; LIMIT + 1]).is_err());
    }

    #[test]
    fn preview_only_opens_for_current_request() {
        let mut s = Session::default();
        s.chat.id = "here".into();
        let image = sample();
        let mut event =
            json!({"id":"one","chat":"elsewhere","data":encode(std::slice::from_ref(&image))[0]});
        s.receive_image(&event);
        assert!(s.thumbnails.is_empty());
        event["chat"] = json!("here");
        s.receive_image(&event);
        assert_eq!(s.thumbnails["one"].bytes, image.bytes);
        event["full"] = json!(true);
        s.receive_image(&event);
        assert!(s.preview.is_none());
        s.preview = Some(Preview {
            id: "one".into(),
            image,
            loading: true,
        });
        s.receive_image(&event);
        assert!(!s.preview.unwrap().loading);
    }
}
