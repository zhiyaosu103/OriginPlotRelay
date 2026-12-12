# Example data

All CSVs retain the original numeric values and row order. Only the headers, delimiters and column selection changed. The data are licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).

- [raman.csv](raman.csv) contains 615 points from Jan Hrabovsky (2026), [Raman spectra of MoS₂ thin films](https://doi.org/10.6084/m9.figshare.35214004.v1), Figshare. Both columns of [MoS2_ns_900_1Hz.txt](https://ndownloader.figshare.com/files/72203431) are included. Raman shift runs in descending order. The source intensity was already normalized.
- [uv-vis.csv](uv-vis.csv) contains 1,274 points from Jia Du and Marcel Risch (2024), [In situ UV–Vis absorption spectroscopy study of the water electrooxidation on cobalt oxide catalysts](https://doi.org/10.5281/zenodo.14330841), Zenodo. From [Figure 3a.csv](https://zenodo.org/records/14330841/files/Figure%203a.csv), pH 12.2, rows 8 onward, columns A, B, F and I give wavelength in nm and absorbance at 1.0, 1.4 and 1.7 V. Plot columns B–D against A.
- [electrochem.csv](electrochem.csv) uses Figure 2.csv from the same Zenodo record, rows 10 onward, column pairs A/B, E/F and I/J for pH 12.2, 13.0 and 14.0. Preserve acquisition order for the return sweep.
- [stdev.csv](stdev.csv) uses Figure 5a.csv from that record, rows 10 onward, columns I/K/L, M/O/P and Q/S/T for 0.10, 0.251 and 1.0 M hydroxide. Each triplet contains potential, current density and the reported standard deviation of current density. Only vertical error bars are shown. Trailing empty rows are omitted.
